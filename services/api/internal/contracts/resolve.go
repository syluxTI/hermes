package contracts

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// ClauseAt resolve, de forma determinística, qual versão de cláusula valia na data do fato gerador.
// É a fonte do "valor esperado" da auditoria de taxas (BR-040, BR-073). Veja ClauseAtTx.
func (s *Service) ClauseAt(ctx context.Context, scope db.Scope, q ClauseQuery) (Resolution, error) {
	var res Resolution
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		res, err = ClauseAtTx(ctx, tx, q)
		return err
	})
	return res, err
}

// ClauseAtTx é ClauseAt dentro da transação (e do escopo de clientes) do chamador.
//
// Passos, sempre os mesmos para a mesma base:
//
//  1. Contratos da empresa que casam com a contraparte: o de ContractID, se informado; senão os que
//     casam com qualquer identificador informado (CNPJ/CPF, nome normalizado, conta financeira).
//     Nenhum → no_contract.
//  2. Dos que casam, ficam os vigentes na data (effective_from ≤ data ≤ effective_to, bordas inclusivas;
//     o encerramento define effective_to). Nenhum vigente → contract_not_in_force, com o contrato e a
//     data de encerramento — o gatilho de cobrança após encerramento (BR-074).
//  3. Candidatas: versões do tipo pedido, não substituídas e não rejeitadas, com
//     valid_from ≤ data ≤ valid_to (bordas inclusivas), em que cada critério da cláusula (modalidade,
//     bandeira, faixa de parcelas) é curinga ou casa com o do fato. Critério não informado na consulta só
//     casa cláusula curinga. Nenhuma → no_clause.
//  4. Vence a mais específica (mais critérios não curinga). Empate entre cláusulas distintas, ou
//     candidatas em mais de um contrato → ambiguous, com as candidatas: nunca se escolhe em silêncio.
//  5. Com OnlyValidated, a vencedora precisa ter validação humana; senão → clause_not_validated (a
//     cláusula vai em Candidates). Não se desce para uma cláusula mais genérica validada: isso trocaria
//     o valor esperado sem ninguém ver (BR-046).
//
// Erros só para consulta malformada (ErrInvalidQuery) ou falha de banco; "não há cláusula" é resultado.
func ClauseAtTx(ctx context.Context, tx pgx.Tx, q ClauseQuery) (Resolution, error) {
	ref := q.Counterparty
	taxID := digitsOnly(ref.TaxID)
	nameKey := CounterpartyKey(ref.Name)
	if q.Date.IsZero() || !oneOf(q.ClauseType, ClauseTypes) {
		return Resolution{}, fmt.Errorf("%w: tipo de cláusula e data são obrigatórios", ErrInvalidQuery)
	}
	if ref.ContractID == nil && (q.CompanyID == uuid.Nil || (taxID == "" && nameKey == "" && ref.FinancialAccountID == nil)) {
		return Resolution{}, fmt.Errorf("%w: informe o contrato, ou a empresa e ao menos um identificador da contraparte", ErrInvalidQuery)
	}
	date := q.Date.Format(time.DateOnly)
	res := Resolution{Candidates: []Clause{}, Date: date}

	const columns = `id, title, counterparty_name, status, effective_from::text, effective_to::text, terminated_at::text,
		(effective_from <= $1::date AND (effective_to IS NULL OR effective_to >= $1::date))`
	var rows pgx.Rows
	var err error
	if ref.ContractID != nil {
		rows, err = tx.Query(ctx, `SELECT `+columns+` FROM contracts WHERE id = $2`, date, *ref.ContractID)
	} else {
		rows, err = tx.Query(ctx, `SELECT `+columns+` FROM contracts
			WHERE company_id = $2
			  AND (($3 <> '' AND counterparty_tax_id = $3) OR ($4 <> '' AND counterparty_key = $4)
			       OR ($5::uuid IS NOT NULL AND financial_account_id = $5::uuid))
			ORDER BY effective_from DESC, id`, date, q.CompanyID, taxID, nameKey, ref.FinancialAccountID)
	}
	if err != nil {
		return res, err
	}
	var all, inForce []ContractRef
	for rows.Next() {
		var c ContractRef
		var active bool
		if err := rows.Scan(&c.ID, &c.Title, &c.CounterpartyName, &c.Status, &c.EffectiveFrom, &c.EffectiveTo,
			&c.TerminatedAt, &active); err != nil {
			rows.Close()
			return res, err
		}
		all = append(all, c)
		if active {
			inForce = append(inForce, c)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}
	if len(all) == 0 {
		res.Outcome = OutcomeNoContract
		res.Reason = "Nenhum contrato cadastrado para esta contraparte."
		return res, nil
	}
	if len(inForce) == 0 {
		// all está ordenado do início de vigência mais recente para o mais antigo: o primeiro é a referência.
		c := all[0]
		res.Outcome = OutcomeContractNotInForce
		res.Contract = &c
		switch {
		case date < c.EffectiveFrom:
			res.Reason = "O contrato só passa a valer em " + c.EffectiveFrom + "."
		case c.TerminatedAt != nil:
			res.Reason = "O contrato foi encerrado em " + *c.TerminatedAt + "."
		default:
			res.Reason = "A vigência do contrato terminou em " + deref(c.EffectiveTo) + "."
		}
		return res, nil
	}
	if len(inForce) == 1 {
		res.Contract = &inForce[0]
	}

	ids := make([]uuid.UUID, len(inForce))
	for i, c := range inForce {
		ids[i] = c.ID
	}
	clauseRows, err := tx.Query(ctx, clauseSelect+`
		WHERE k.contract_id = ANY($1) AND k.clause_type = $2
		  AND k.replaced_at IS NULL AND k.validation_status <> 'rejected'
		  AND k.valid_from <= $3::date AND (k.valid_to IS NULL OR k.valid_to >= $3::date)
		ORDER BY k.contract_id, k.lineage_id, k.version`, ids, q.ClauseType, date)
	if err != nil {
		return res, err
	}
	inDate, err := collectClauses(clauseRows)
	if err != nil {
		return res, err
	}

	crit := Criteria{Modality: normalizeCriterion(q.Criteria.Modality), Brand: normalizeCriterion(q.Criteria.Brand),
		Installments: q.Criteria.Installments}
	best := -1
	var top, matched []Clause
	for _, k := range inDate {
		score, ok := specificity(k, crit)
		if !ok {
			continue
		}
		matched = append(matched, k)
		switch {
		case score > best:
			best, top = score, []Clause{k}
		case score == best:
			top = append(top, k)
		}
	}
	if distinctContracts(matched) > 1 {
		// Especificidade só desempata dentro de um contrato; entre contratos a decisão é humana.
		top = matched
	}
	switch {
	case len(top) == 0:
		res.Outcome = OutcomeNoClause
		res.Reason = "Nenhuma cláusula deste tipo vigente na data para os critérios informados."
	case len(top) > 1:
		res.Outcome = OutcomeAmbiguous
		res.Candidates = top
		res.Reason = fmt.Sprintf("%d cláusulas igualmente específicas valem na data; a escolha exige revisão humana.", len(top))
		if distinctContracts(top) > 1 {
			res.Contract = nil
			res.Reason = "Mais de um contrato vigente com a contraparte tem cláusula aplicável; a escolha exige revisão humana."
		}
	case q.OnlyValidated && !top[0].Validated:
		res.Outcome = OutcomeNotValidated
		res.Candidates = top
		res.Reason = "A cláusula vigente na data ainda não tem validação humana e não pode fundamentar conclusão."
	default:
		winner := top[0]
		res.Outcome = OutcomeFound
		res.Clause = &winner
	}
	if res.Contract == nil && len(top) > 0 && distinctContracts(top) == 1 {
		for i := range inForce {
			if inForce[i].ID == top[0].ContractID {
				res.Contract = &inForce[i]
			}
		}
	}
	return res, nil
}

// specificity diz se a cláusula se aplica aos critérios do fato e com quantos critérios não curinga.
func specificity(k Clause, c Criteria) (int, bool) {
	score := 0
	if k.Modality != "" {
		if k.Modality != c.Modality {
			return 0, false
		}
		score++
	}
	if k.Brand != "" {
		if k.Brand != c.Brand {
			return 0, false
		}
		score++
	}
	if k.InstallmentsMin != nil || k.InstallmentsMax != nil {
		if c.Installments == nil {
			return 0, false
		}
		n := *c.Installments
		if (k.InstallmentsMin != nil && n < *k.InstallmentsMin) || (k.InstallmentsMax != nil && n > *k.InstallmentsMax) {
			return 0, false
		}
		score++
	}
	return score, true
}

func distinctContracts(clauses []Clause) int {
	seen := map[uuid.UUID]bool{}
	for _, k := range clauses {
		seen[k.ContractID] = true
	}
	return len(seen)
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

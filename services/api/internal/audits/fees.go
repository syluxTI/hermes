package audits

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// FeeGroupings são os agrupamentos aceitos pela análise de taxas.
var FeeGroupings = []string{"account", "provider", "fee_type", "modality", "month"}

type FeeAnalysisFilter struct {
	ClientID    *uuid.UUID
	CompanyID   *uuid.UUID
	AccountID   *uuid.UUID
	ProviderKey string
	FeeTypes    []string
	DateFrom    *string
	DateTo      *string
	GroupBy     string
}

// FeeAnalysisRow compara, para um grupo e uma moeda, a taxa efetiva com a contratada — só com dados
// reais. Percentuais em pontos percentuais, com 8 casas. Todo campo nulo significa "desconhecido".
//
// A comparação é sempre de igual para igual: contracted_rate e contracted_effective_rate cobrem o mesmo
// subconjunto — as cobranças com valor-base conhecido cujo valor esperado veio de cláusula contratual
// validada. O que não tem base documental aparece à parte, e nunca como taxa contratada zero.
type FeeAnalysisRow struct {
	GroupKey   *string `json:"group_key"`
	GroupLabel *string `json:"group_label"`
	Currency   string  `json:"currency"`

	FeeCount      int64   `json:"fee_count"`
	ChargedAmount string  `json:"charged_amount"`
	BaseCount     int64   `json:"base_count"`
	BaseAmount    *string `json:"base_amount"`
	EffectiveRate *string `json:"effective_rate"`

	ContractedCount         int64   `json:"contracted_count"`
	ContractedBaseAmount    *string `json:"contracted_base_amount"`
	ContractedChargedAmount *string `json:"contracted_charged_amount"`
	ContractedExpected      *string `json:"contracted_expected_amount"`
	ContractedDifference    *string `json:"contracted_difference_amount"`
	ContractedEffectiveRate *string `json:"contracted_effective_rate"`
	ContractedRate          *string `json:"contracted_rate"`

	OtherSourceCount   int64   `json:"other_source_count"`
	NoBasisCount       int64   `json:"no_basis_count"`
	NoBasisCharged     *string `json:"no_basis_charged_amount"`
	UnderReviewCount   int64   `json:"under_review_count"`
	NotAuditedCount    int64   `json:"not_audited_count"`
	NotAuditedCharged  *string `json:"not_audited_charged_amount"`
	DivergenceCount    int64   `json:"divergence_count"`
	FinancialImpact    *string `json:"financial_impact"`
	ContractedStatus   string  `json:"contracted_status"`
	ContractedStatusWh string  `json:"contracted_status_reason"`
}

type FeeAnalysis struct {
	Data []FeeAnalysisRow `json:"data"`
	Meta FeeAnalysisMeta  `json:"meta"`
}

type FeeAnalysisMeta struct {
	GroupBy     string            `json:"group_by"`
	DateFrom    *string           `json:"date_from"`
	DateTo      *string           `json:"date_to"`
	Timezone    string            `json:"timezone"`
	GeneratedAt time.Time         `json:"generated_at"`
	Truncated   bool              `json:"truncated"`
	Definitions map[string]string `json:"definitions"`
}

const feeAnalysisLimit = 500

var feeGroupExpr = map[string][2]string{
	"account":  {"t.financial_account_id::text", "max(coalesce(fa.display_name, '') || CASE WHEN fa.institution_name IS NOT NULL AND fa.institution_name <> '' THEN ' · ' || fa.institution_name ELSE '' END)"},
	"provider": {"nullif(pf.provider_key, '')", "max(nullif(pf.provider_key, ''))"},
	"fee_type": {"pf.fee_type", "max(pf.fee_type)"},
	"modality": {"nullif(coalesce(t.metadata->>'modality', t.metadata->>'payment_method', ''), '')", "max(nullif(coalesce(t.metadata->>'modality', t.metadata->>'payment_method', ''), ''))"},
	"month":    {"to_char(date_trunc('month', t.occurred_at AT TIME ZONE '" + txfilter.InstanceTimezone + "'), 'YYYY-MM-DD')", "NULL::text"},
}

const contractedCond = `f.expected_value IS NOT NULL AND f.expected_source_validated
	AND f.expected_source IN ('contract_clause', 'contract_amendment', 'fee_table')`

// FeeAnalysis devolve o comparativo taxa efetiva × contratada do recorte.
func (s *Service) FeeAnalysis(ctx context.Context, scope db.Scope, f FeeAnalysisFilter) (*FeeAnalysis, error) {
	if f.GroupBy == "" {
		f.GroupBy = "provider"
	}
	group := feeGroupExpr[f.GroupBy]
	var a args
	conds := []string{"t.deleted_at IS NULL"}
	if f.ClientID != nil {
		conds = append(conds, "pf.client_id = "+a.add(*f.ClientID))
	}
	if f.CompanyID != nil {
		conds = append(conds, "t.company_id = "+a.add(*f.CompanyID))
	}
	if f.AccountID != nil {
		conds = append(conds, "t.financial_account_id = "+a.add(*f.AccountID))
	}
	if f.ProviderKey != "" {
		conds = append(conds, "pf.provider_key = "+a.add(f.ProviderKey))
	}
	if len(f.FeeTypes) > 0 {
		conds = append(conds, "pf.fee_type = ANY("+a.add(f.FeeTypes)+"::text[])")
	}
	tz := a.add(txfilter.InstanceTimezone)
	if f.DateFrom != nil {
		conds = append(conds, "(t.occurred_at AT TIME ZONE "+tz+")::date >= "+a.add(*f.DateFrom)+"::date")
	}
	if f.DateTo != nil {
		conds = append(conds, "(t.occurred_at AT TIME ZONE "+tz+")::date <= "+a.add(*f.DateTo)+"::date")
	}
	// tz é usado nos filtros de data; quando não há filtro de data o parâmetro ainda precisa aparecer na consulta.
	conds = append(conds, tz+"::text IS NOT NULL")

	const base = `(t.currency = pf.currency AND t.gross_amount > 0)`
	query := `
		SELECT ` + group[0] + ` AS group_key, ` + group[1] + ` AS group_label, pf.currency,
		       count(*),
		       sum(pf.charged_amount)::text,
		       count(*) FILTER (WHERE ` + base + `),
		       (sum(t.gross_amount) FILTER (WHERE ` + base + `))::text,
		       round(sum(pf.charged_amount) FILTER (WHERE ` + base + `) * 100
		             / nullif(sum(t.gross_amount) FILTER (WHERE ` + base + `), 0), 8)::text,
		       count(*) FILTER (WHERE ` + contractedCond + `),
		       (sum(t.gross_amount) FILTER (WHERE ` + contractedCond + ` AND ` + base + `))::text,
		       (sum(pf.charged_amount) FILTER (WHERE ` + contractedCond + `))::text,
		       (sum(f.expected_value) FILTER (WHERE ` + contractedCond + `))::text,
		       (sum(f.difference_value) FILTER (WHERE ` + contractedCond + `))::text,
		       round(sum(pf.charged_amount) FILTER (WHERE ` + contractedCond + ` AND ` + base + `) * 100
		             / nullif(sum(t.gross_amount) FILTER (WHERE ` + contractedCond + ` AND ` + base + `), 0), 8)::text,
		       round(sum(f.expected_value) FILTER (WHERE ` + contractedCond + ` AND ` + base + `) * 100
		             / nullif(sum(t.gross_amount) FILTER (WHERE ` + contractedCond + ` AND ` + base + `), 0), 8)::text,
		       count(*) FILTER (WHERE f.id IS NOT NULL AND f.expected_value IS NOT NULL AND NOT (` + contractedCond + `)),
		       count(*) FILTER (WHERE f.classification = 'no_documentary_basis_found'),
		       (sum(pf.charged_amount) FILTER (WHERE f.classification = 'no_documentary_basis_found'))::text,
		       count(*) FILTER (WHERE f.id IS NOT NULL AND f.expected_value IS NULL
		                              AND f.classification <> 'no_documentary_basis_found'),
		       count(*) FILTER (WHERE f.id IS NULL),
		       (sum(pf.charged_amount) FILTER (WHERE f.id IS NULL))::text,
		       count(*) FILTER (WHERE f.financial_impact > 0),
		       sum(f.financial_impact)::text
		  FROM payment_fees pf
		  JOIN transactions t ON t.id = pf.transaction_id
		  LEFT JOIN financial_accounts fa ON fa.id = t.financial_account_id
		  LEFT JOIN audit_findings f ON f.payment_fee_id = pf.id AND f.active` + where(conds) + `
		 GROUP BY 1, pf.currency
		 ORDER BY sum(pf.charged_amount) DESC, 1 NULLS LAST, pf.currency
		 LIMIT ` + a.add(feeAnalysisLimit+1)
	if f.GroupBy == "month" {
		query = `SELECT * FROM (` + query + `) q ORDER BY group_key NULLS LAST, currency`
	}

	out := &FeeAnalysis{Data: []FeeAnalysisRow{}, Meta: FeeAnalysisMeta{
		GroupBy: f.GroupBy, DateFrom: f.DateFrom, DateTo: f.DateTo, Timezone: txfilter.InstanceTimezone,
		GeneratedAt: s.now().UTC(),
		Definitions: map[string]string{
			"effective_rate":            "Soma do valor cobrado ÷ soma do valor-base (bruto da transação), só das cobranças com valor-base conhecido na mesma moeda.",
			"contracted_rate":           "Soma do valor esperado ÷ soma do valor-base, só das cobranças auditadas cujo valor esperado veio de cláusula contratual validada por humano.",
			"contracted_effective_rate": "Taxa efetiva do mesmo subconjunto usado na taxa contratada: é esta que se compara com a contratada.",
			"no_basis":                  "Cobranças auditadas sem base documental localizada. Não são cobranças indevidas: falta localizar a base.",
			"not_audited":               "Cobranças que ainda não passaram por nenhuma auditoria. Execute uma auditoria para o período.",
		},
	}}
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, a.values...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r FeeAnalysisRow
			if err := rows.Scan(&r.GroupKey, &r.GroupLabel, &r.Currency, &r.FeeCount, &r.ChargedAmount, &r.BaseCount,
				&r.BaseAmount, &r.EffectiveRate, &r.ContractedCount, &r.ContractedBaseAmount, &r.ContractedChargedAmount,
				&r.ContractedExpected, &r.ContractedDifference, &r.ContractedEffectiveRate, &r.ContractedRate,
				&r.OtherSourceCount, &r.NoBasisCount, &r.NoBasisCharged, &r.UnderReviewCount, &r.NotAuditedCount,
				&r.NotAuditedCharged, &r.DivergenceCount, &r.FinancialImpact); err != nil {
				return err
			}
			switch {
			case r.ContractedCount > 0 && r.ContractedCount == r.FeeCount:
				r.ContractedStatus = "complete"
			case r.ContractedCount > 0:
				r.ContractedStatus = "partial"
				r.ContractedStatusWh = "Só parte das cobranças do grupo tem taxa contratada validada; a comparação cobre apenas essa parte."
			case r.NotAuditedCount == r.FeeCount:
				r.ContractedStatus = "not_audited"
				r.ContractedStatusWh = "Nenhuma cobrança do grupo foi auditada ainda."
			case r.NoBasisCount > 0:
				r.ContractedStatus = "no_documentary_basis"
				r.ContractedStatusWh = "Sem base documental localizada: não há contrato, tabela de taxas ou cláusula validada para estas cobranças."
			default:
				r.ContractedStatus = "unavailable"
				r.ContractedStatusWh = "Há base para o valor esperado, mas não é cláusula contratual validada por humano (cláusula pendente de validação ou valor informado pela origem do dado)."
			}
			out.Data = append(out.Data, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	if len(out.Data) > feeAnalysisLimit {
		out.Data, out.Meta.Truncated = out.Data[:feeAnalysisLimit], true
	}
	return out, nil
}

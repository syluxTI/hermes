package tax

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// Profile é uma versão do perfil tributário de uma empresa.
type Profile struct {
	ID                    uuid.UUID  `json:"id"`
	ClientID              uuid.UUID  `json:"client_id"`
	CompanyID             uuid.UUID  `json:"company_id"`
	Version               int        `json:"version"`
	Regime                string     `json:"regime"`
	EffectiveFrom         string     `json:"effective_from"`
	EffectiveTo           *string    `json:"effective_to"`
	MainCNAE              *string    `json:"main_cnae"`
	SecondaryCNAEs        []string   `json:"secondary_cnaes"`
	StateRegistration     *string    `json:"state_registration"`
	MunicipalRegistration *string    `json:"municipal_registration"`
	ICMSState             *string    `json:"icms_state"`
	ISSMunicipality       *string    `json:"iss_municipality"`
	Classifications       []string   `json:"classifications"`
	WithholdingNotes      *string    `json:"withholding_notes"`
	DeclaredByName        *string    `json:"declared_by_name"`
	Reason                string     `json:"reason"`
	SourceDocumentID      *uuid.UUID `json:"source_document_id"`
	SourceDocumentTitle   *string    `json:"source_document_title"`
	ChangeKind            string     `json:"change_kind"`
	ReplacedAt            *time.Time `json:"replaced_at"`
	ReplacedByID          *uuid.UUID `json:"replaced_by_id"`
	CreatedBy             *uuid.UUID `json:"created_by"`
	CreatedByName         *string    `json:"created_by_name"`
	CreatedAt             time.Time  `json:"created_at"`
	// InForce: versão não substituída cuja vigência contém a data de referência da consulta.
	InForce bool `json:"in_force"`
}

// CurrentProfile é a resposta de "qual perfil vale na data". Sem perfil, o regime é undefined
// e Reason explica por quê: nada é presumido a partir do cadastro ou de qualquer outro dado.
type CurrentProfile struct {
	CompanyID uuid.UUID `json:"company_id"`
	On        string    `json:"on"`
	Profile   *Profile  `json:"profile"`
	Regime    string    `json:"regime"`
	Reason    *string   `json:"reason"`
}

// ProfileInput é o pedido de escrita de perfil, ainda não validado.
type ProfileInput struct {
	Mode                  string
	CompanyID             uuid.UUID
	TargetID              *uuid.UUID
	Regime                string
	EffectiveFrom         string
	EffectiveTo           *string
	MainCNAE              *string
	SecondaryCNAEs        []string
	StateRegistration     *string
	MunicipalRegistration *string
	ICMSState             *string
	ISSMunicipality       *string
	Classifications       []string
	WithholdingNotes      *string
	DeclaredByName        *string
	Reason                string
	SourceDocumentID      *uuid.UUID
}

const profileColumns = `p.id, p.client_id, p.company_id, p.version, p.regime, p.effective_from::text, p.effective_to::text,
	p.main_cnae, p.secondary_cnaes, p.state_registration, p.municipal_registration, p.icms_state::text,
	p.iss_municipality, p.classifications, p.withholding_notes, p.declared_by_name, p.reason,
	p.source_document_id, (SELECT d.title FROM documents d WHERE d.id = p.source_document_id),
	p.change_kind, p.replaced_at, p.replaced_by_id, p.created_by,
	(SELECT u.full_name FROM users u WHERE u.id = p.created_by), p.created_at`

func scanProfile(row pgx.Row) (Profile, error) {
	var p Profile
	err := row.Scan(&p.ID, &p.ClientID, &p.CompanyID, &p.Version, &p.Regime, &p.EffectiveFrom, &p.EffectiveTo,
		&p.MainCNAE, &p.SecondaryCNAEs, &p.StateRegistration, &p.MunicipalRegistration, &p.ICMSState,
		&p.ISSMunicipality, &p.Classifications, &p.WithholdingNotes, &p.DeclaredByName, &p.Reason,
		&p.SourceDocumentID, &p.SourceDocumentTitle, &p.ChangeKind, &p.ReplacedAt, &p.ReplacedByID,
		&p.CreatedBy, &p.CreatedByName, &p.CreatedAt)
	if p.SecondaryCNAEs == nil {
		p.SecondaryCNAEs = []string{}
	}
	if p.Classifications == nil {
		p.Classifications = []string{}
	}
	return p, err
}

func listProfilesTx(ctx context.Context, tx pgx.Tx, companyID uuid.UUID, onlyActive bool) ([]Profile, error) {
	query := `SELECT ` + profileColumns + ` FROM tax_profiles p WHERE p.company_id = $1`
	if onlyActive {
		query += ` AND p.replaced_at IS NULL`
	}
	rows, err := tx.Query(ctx, query+` ORDER BY p.effective_from DESC, p.version DESC`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Profile{}
	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ListProfiles devolve todo o histórico da empresa, inclusive versões substituídas por correção.
func (s *Service) ListProfiles(ctx context.Context, scope db.Scope, companyID uuid.UUID) ([]Profile, error) {
	var out []Profile
	today := s.today()
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := loadCompany(ctx, tx, companyID, false); err != nil {
			return err
		}
		var err error
		out, err = listProfilesTx(ctx, tx, companyID, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].InForce = out[i].ReplacedAt == nil && covers(out[i].EffectiveFrom, out[i].EffectiveTo, today)
	}
	return out, nil
}

// CurrentProfile devolve o perfil em vigor na data (hoje, se on for vazio).
func (s *Service) CurrentProfile(ctx context.Context, scope db.Scope, companyID uuid.UUID, on string) (*CurrentProfile, error) {
	if on == "" {
		on = s.today()
	}
	out := &CurrentProfile{CompanyID: companyID, On: on, Regime: RegimeUndefined}
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := loadCompany(ctx, tx, companyID, false); err != nil {
			return err
		}
		profiles, err := listProfilesTx(ctx, tx, companyID, true)
		if err != nil {
			return err
		}
		for i := range profiles {
			if covers(profiles[i].EffectiveFrom, profiles[i].EffectiveTo, on) {
				profiles[i].InForce = true
				out.Profile = &profiles[i]
				out.Regime = profiles[i].Regime
				break
			}
		}
		var reason string
		switch {
		case out.Profile == nil && len(profiles) == 0:
			reason = "A empresa não tem perfil tributário registrado. O regime não é presumido: registre o perfil com o documento de origem."
		case out.Profile == nil:
			reason = "Nenhuma versão do perfil tributário tem vigência que contenha " + on + ". O regime não é presumido para datas sem cobertura."
		case out.Regime == RegimeUndefined:
			reason = "O perfil em vigor não declara regime tributário. O regime só é definido por declaração do cliente com documento de origem."
		}
		if reason != "" {
			out.Reason = &reason
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func validateProfile(in *ProfileInput) error {
	e := &ValidationError{}
	in.Mode = strings.TrimSpace(in.Mode)
	if !contains([]string{"create", "supersede", "correct"}, in.Mode) {
		e.add("mode", "invalid_value", "mode deve ser create, supersede ou correct")
	}
	if in.CompanyID == uuid.Nil {
		e.add("company_id", "required", "company_id é obrigatório")
	}
	if in.Mode == "correct" && in.TargetID == nil {
		e.add("target_id", "required", "A correção exige target_id, a versão a substituir")
	}
	in.Regime = strings.TrimSpace(in.Regime)
	if in.Regime == "" {
		// Ausência de regime é "não definido": nunca se escolhe um por omissão.
		in.Regime = RegimeUndefined
	}
	if !contains(Regimes, in.Regime) {
		e.add("regime", "invalid_value", "regime inválido")
	}
	from, okFrom := parseDate(in.EffectiveFrom)
	if !okFrom {
		e.add("effective_from", "invalid_date", "effective_from deve estar em AAAA-MM-DD")
	} else {
		in.EffectiveFrom = from.Format(time.DateOnly)
	}
	in.EffectiveTo = trimPtr(in.EffectiveTo)
	if in.EffectiveTo != nil {
		to, ok := parseDate(*in.EffectiveTo)
		switch {
		case !ok:
			e.add("effective_to", "invalid_date", "effective_to deve estar em AAAA-MM-DD")
		case okFrom && to.Before(from):
			e.add("effective_to", "before_start", "effective_to não pode ser anterior a effective_from")
		default:
			value := to.Format(time.DateOnly)
			in.EffectiveTo = &value
		}
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Reason == "" {
		e.add("reason", "required", "O motivo do registro é obrigatório")
	}
	in.DeclaredByName = trimPtr(in.DeclaredByName)
	if in.Regime != RegimeUndefined {
		if in.DeclaredByName == nil {
			e.add("declared_by_name", "required", "Definir o regime exige o nome de quem o declarou pelo cliente")
		}
		if in.SourceDocumentID == nil {
			e.add("source_document_id", "required", "Definir o regime exige o documento de origem da declaração")
		}
	}
	cnae := func(field string, value string) (string, bool) {
		digits := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			if r == '.' || r == '-' || r == '/' || r == ' ' {
				return -1
			}
			return 'x'
		}, value)
		if !cnaePattern.MatchString(digits) {
			e.add(field, "invalid_value", "CNAE deve ter 7 dígitos")
			return "", false
		}
		return digits, true
	}
	in.MainCNAE = trimPtr(in.MainCNAE)
	if in.MainCNAE != nil {
		if digits, ok := cnae("main_cnae", *in.MainCNAE); ok {
			in.MainCNAE = &digits
		}
	}
	secondary := []string{}
	for _, raw := range in.SecondaryCNAEs {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		if digits, ok := cnae("secondary_cnaes", raw); ok && !contains(secondary, digits) {
			secondary = append(secondary, digits)
		}
	}
	in.SecondaryCNAEs = secondary
	in.ICMSState = trimPtr(in.ICMSState)
	if in.ICMSState != nil {
		upper := strings.ToUpper(*in.ICMSState)
		in.ICMSState = &upper
		if !statePattern.MatchString(upper) {
			e.add("icms_state", "invalid_value", "icms_state deve ser a sigla da UF")
		}
	}
	in.ISSMunicipality = trimPtr(in.ISSMunicipality)
	if in.ISSMunicipality != nil && !municipalityPattern.MatchString(*in.ISSMunicipality) {
		e.add("iss_municipality", "invalid_value", "iss_municipality deve ser o código IBGE de 7 dígitos")
	}
	classifications := []string{}
	for _, raw := range in.Classifications {
		if item := strings.TrimSpace(raw); item != "" && !contains(classifications, item) {
			classifications = append(classifications, item)
		}
	}
	in.Classifications = classifications
	in.StateRegistration = trimPtr(in.StateRegistration)
	in.MunicipalRegistration = trimPtr(in.MunicipalRegistration)
	in.WithholdingNotes = trimPtr(in.WithholdingNotes)
	return e.orNil()
}

// SaveProfile grava uma nova versão do perfil. Nada é sobrescrito: create insere a primeira,
// supersede encerra a vigência da mais recente e abre outra, correct marca a versão alvo como
// substituída e grava a corrigida. Na mesma transação, companies.tax_regime passa a refletir o
// regime em vigor hoje, com o mesmo registro de trilha que o cadastro de empresas usa.
func (s *Service) SaveProfile(ctx context.Context, scope db.Scope, in ProfileInput, actor Actor) (*Profile, error) {
	if err := validateProfile(&in); err != nil {
		return nil, err
	}
	today := s.today()
	var saved Profile
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		company, err := loadCompany(ctx, tx, in.CompanyID, true)
		if err != nil {
			return err
		}
		if in.SourceDocumentID != nil {
			var docClient uuid.UUID
			err := tx.QueryRow(ctx, `SELECT client_id FROM documents WHERE id = $1 AND purged_at IS NULL`,
				*in.SourceDocumentID).Scan(&docClient)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && docClient != company.ClientID) {
				return invalid("source_document_id", "not_found", "Documento de origem inexistente para o cliente desta empresa")
			}
			if err != nil {
				return err
			}
		}
		active, err := listProfilesTx(ctx, tx, in.CompanyID, true)
		if err != nil {
			return err
		}
		var version int
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(version), 0) + 1 FROM tax_profiles WHERE company_id = $1`,
			in.CompanyID).Scan(&version); err != nil {
			return err
		}
		id := uuid.New()
		changeKind := "created"
		action := "tax.profile_created"
		var before any

		switch in.Mode {
		case "create":
			if len(active) > 0 {
				return ErrProfileExists
			}
		case "supersede":
			if len(active) == 0 {
				return ErrNoPrevious
			}
			latest := active[0]
			if in.EffectiveFrom <= latest.EffectiveFrom {
				return invalid("effective_from", "not_after_previous",
					"A nova vigência deve começar depois do início da versão anterior ("+latest.EffectiveFrom+")")
			}
			if latest.EffectiveTo == nil || *latest.EffectiveTo >= in.EffectiveFrom {
				if _, err := tx.Exec(ctx, `UPDATE tax_profiles SET effective_to = $2::date WHERE id = $1`,
					latest.ID, dayBefore(in.EffectiveFrom)); err != nil {
					return err
				}
			}
			changeKind, action, before = "superseded", "tax.profile_superseded", latest
		case "correct":
			var target *Profile
			for i := range active {
				if active[i].ID == *in.TargetID {
					target = &active[i]
				}
			}
			if target == nil {
				var exists bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tax_profiles WHERE id = $1 AND company_id = $2)`,
					*in.TargetID, in.CompanyID).Scan(&exists); err != nil {
					return err
				}
				if exists {
					return ErrReplaced
				}
				return ErrNotFound
			}
			// A restrição de exclusão não admite as duas versões em vigor ao mesmo tempo e a chave
			// estrangeira de replaced_by_id exige que o destino exista: a versão alvo aponta para si
			// mesma até a corrigida ser gravada, logo abaixo.
			if _, err := tx.Exec(ctx, `UPDATE tax_profiles SET replaced_at = now(), replaced_by_id = id WHERE id = $1`,
				target.ID); err != nil {
				return err
			}
			changeKind, action, before = "corrected", "tax.profile_corrected", *target
		}

		_, err = tx.Exec(ctx,
			`INSERT INTO tax_profiles (id, client_id, company_id, version, regime, effective_from, effective_to,
			        main_cnae, secondary_cnaes, state_registration, municipal_registration, icms_state,
			        iss_municipality, classifications, withholding_notes, declared_by_name, reason,
			        source_document_id, change_kind, created_by)
			 VALUES ($1, $2, $3, $4, $5, $6::date, $7::date, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)`,
			id, company.ClientID, in.CompanyID, version, in.Regime, in.EffectiveFrom, in.EffectiveTo,
			in.MainCNAE, in.SecondaryCNAEs, in.StateRegistration, in.MunicipalRegistration, in.ICMSState,
			in.ISSMunicipality, in.Classifications, in.WithholdingNotes, in.DeclaredByName, in.Reason,
			in.SourceDocumentID, changeKind, actor.UserID)
		if err != nil {
			return err
		}
		if in.Mode == "correct" {
			if _, err := tx.Exec(ctx, `UPDATE tax_profiles SET replaced_by_id = $2 WHERE id = $1`, *in.TargetID, id); err != nil {
				return err
			}
		}
		saved, err = scanProfile(tx.QueryRow(ctx, `SELECT `+profileColumns+` FROM tax_profiles p WHERE p.id = $1`, id))
		if err != nil {
			return err
		}
		saved.InForce = covers(saved.EffectiveFrom, saved.EffectiveTo, today)
		if err := ops.LogTx(ctx, tx, actor.entry(&company.ClientID, action, "tax_profile", id.String(), before, saved)); err != nil {
			return err
		}
		return syncCompanyRegime(ctx, tx, company, today, in.Reason, actor)
	})
	if err != nil {
		return nil, translateWrite(err)
	}
	return &saved, nil
}

// syncCompanyRegime mantém companies.tax_regime igual ao regime do perfil em vigor hoje; se os
// perfis existentes não cobrem hoje, o cadastro volta a "undefined" — nunca fica um regime sem lastro.
func syncCompanyRegime(ctx context.Context, tx pgx.Tx, company *companyRef, today, reason string, actor Actor) error {
	active, err := listProfilesTx(ctx, tx, company.ID, true)
	if err != nil {
		return err
	}
	regime := RegimeUndefined
	for _, p := range active {
		if covers(p.EffectiveFrom, p.EffectiveTo, today) {
			regime = p.Regime
			break
		}
	}
	if regime == company.TaxRegime {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE companies SET tax_regime = $2 WHERE id = $1`, company.ID, regime); err != nil {
		return err
	}
	return ops.LogTx(ctx, tx, actor.entry(&company.ClientID, "companies.tax_regime_changed", "company", company.ID.String(),
		map[string]string{"tax_regime": company.TaxRegime},
		map[string]string{"tax_regime": regime, "reason": reason, "origin": "tax_profile"}))
}

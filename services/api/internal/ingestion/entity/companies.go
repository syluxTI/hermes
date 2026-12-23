package entity

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/normalize"
	"github.com/sylux/hermes/services/api/internal/tenancy"
)

var regimeWords = map[string]string{
	"simples_nacional":  "simples_nacional",
	"simples nacional":  "simples_nacional",
	"simples":           "simples_nacional",
	"mei":               "simples_nacional",
	"lucro_presumido":   "lucro_presumido",
	"lucro presumido":   "lucro_presumido",
	"presumido":         "lucro_presumido",
	"lucro_real":        "lucro_real",
	"lucro real":        "lucro_real",
	"real":              "lucro_real",
	"undefined":         "undefined",
	"indefinido":        "undefined",
	"nao definido":      "undefined",
	"nao informado":     "undefined",
	"sem enquadramento": "undefined",
}

var addressFields = []struct {
	field model.Field
	name  string
}{
	{model.FieldAddressStreet, "street"},
	{model.FieldAddressNumber, "number"},
	{model.FieldAddressComplement, "complement"},
	{model.FieldAddressDistrict, "district"},
	{model.FieldAddressCity, "city"},
}

var addressMax = func() map[string]int {
	limits := map[string]int{}
	for _, limit := range tenancy.AddressLimits {
		limits[limit.Name] = limit.Max
	}
	return limits
}()

var companiesDescriptor = &Descriptor{
	target:     model.TargetCompanies,
	label:      "Empresas",
	recordType: "company",
	permission: "companies.write",
	specs: []fieldSpec{
		{key: model.FieldLegalName, label: "Razão social", required: true,
			description: "Razão social da empresa.",
			synonyms: []string{"razao social", "razao", "legal name", "nome", "nome da empresa", "empresa",
				"razao social da empresa"}},
		{key: model.FieldTradeName, label: "Nome fantasia",
			description: "Nome fantasia ou nome comercial.",
			synonyms:    []string{"nome fantasia", "fantasia", "trade name", "nome comercial"}},
		{key: model.FieldTaxID, label: "CNPJ", required: true,
			description: "CNPJ da empresa, numérico ou alfanumérico, com dígitos verificadores corretos.",
			synonyms:    []string{"cnpj", "cnpj da empresa", "documento", "tax id"}},
		{key: model.FieldTaxRegime, label: "Regime tributário",
			description: "simples_nacional, lucro_presumido ou lucro_real. Sem coluna legível, a empresa nasce " +
				"com o enquadramento indefinido: o regime nunca é presumido.",
			synonyms: []string{"regime tributario", "regime", "enquadramento", "tax regime",
				"regime de tributacao"}},
		{key: model.FieldMainActivityCNAE, label: "CNAE principal",
			description: "Código CNAE de 7 dígitos, com ou sem máscara (6201-5/01).",
			synonyms:    []string{"cnae", "cnae principal", "atividade principal", "codigo cnae"}},
		{key: model.FieldAddressStreet, label: "Endereço: logradouro",
			description: "Rua, avenida ou equivalente.",
			synonyms:    []string{"logradouro", "endereco", "rua", "avenida"}},
		{key: model.FieldAddressNumber, label: "Endereço: número",
			description: "Número do imóvel.",
			synonyms:    []string{"numero", "numero do endereco", "num"}},
		{key: model.FieldAddressComplement, label: "Endereço: complemento",
			description: "Sala, bloco ou andar.",
			synonyms:    []string{"complemento", "compl"}},
		{key: model.FieldAddressDistrict, label: "Endereço: bairro",
			description: "Bairro ou distrito.",
			synonyms:    []string{"bairro", "distrito"}},
		{key: model.FieldAddressCity, label: "Endereço: cidade",
			description: "Município.",
			synonyms:    []string{"cidade", "municipio"}},
		{key: model.FieldAddressState, label: "Endereço: UF",
			description: "Sigla de duas letras da unidade federativa.",
			synonyms:    []string{"uf", "estado", "unidade federativa"}},
		{key: model.FieldAddressPostalCode, label: "Endereço: CEP",
			description: "CEP de 8 dígitos, com ou sem hífen.",
			synonyms:    []string{"cep", "codigo postal", "postal code"}},
		{key: model.FieldStatus, label: "Situação",
			description: "active, inactive ou archived. Sem coluna, a empresa nasce ativa.",
			synonyms:    []string{"situacao", "status", "situacao da empresa"}},
	},
	normalizeRow: normalizeCompany,
	naturalKey:   func(r Record) string { return "cnpj:" + r.Get(model.FieldTaxID) },
	existing:     existingByTaxID("companies"),
	promote:      promoteCompanies,
}

func normalizeTaxRegime(get func(model.Field) string, found *issues) string {
	raw := strings.TrimSpace(get(model.FieldTaxRegime))
	if raw == "" {
		return tenancy.TaxRegimeUndefined
	}
	regime, ok := regimeWords[normalize.Key(raw)]
	if !ok || !tenancy.ValidTaxRegime(regime) {
		found.warn(model.FieldTaxRegime, model.CodeInvalidValue,
			"O regime tributário %q não foi reconhecido. A empresa entra com o enquadramento indefinido: "+
				"o regime nunca é presumido a partir de texto que o sistema não sabe ler.", raw)
		return tenancy.TaxRegimeUndefined
	}
	return regime
}

func normalizeAddress(get func(model.Field) string, out *Record, found *issues) {
	for _, part := range addressFields {
		max := addressMax[part.name]
		value := normalize.CleanText(get(part.field), max*4)
		if value == "" {
			continue
		}
		if utf8.RuneCountInString(value) > max {
			found.fail(part.field, model.CodeTooLong, "O campo de endereço %q passa de %d caracteres.",
				part.name, max)
			continue
		}
		out.Set(part.field, value)
	}
	if raw := strings.TrimSpace(get(model.FieldAddressState)); raw != "" {
		state, ok := tenancy.NormalizeFederalUnit(raw)
		if !ok {
			found.fail(model.FieldAddressState, model.CodeInvalidValue, "A UF %q não existe.", raw)
		} else {
			out.Set(model.FieldAddressState, state)
		}
	}
	if raw := strings.TrimSpace(get(model.FieldAddressPostalCode)); raw != "" {
		code, ok := tenancy.NormalizePostalCode(raw)
		if !ok {
			found.fail(model.FieldAddressPostalCode, model.CodeInvalidFormat, "O CEP deve ter 8 dígitos.")
		} else {
			out.Set(model.FieldAddressPostalCode, code)
		}
	}
}

func normalizeCompany(get func(model.Field) string, _ model.Mapping, _ Options, out *Record, found *issues) {
	out.Set(model.FieldLegalName, normalizeName(get, model.FieldLegalName, "razão social", found))
	out.Set(model.FieldTaxID, normalizeCNPJ(get, model.FieldTaxID, found))
	out.Set(model.FieldTradeName, normalize.CleanText(get(model.FieldTradeName), tenancy.MaxNameLength))
	out.Set(model.FieldTaxRegime, normalizeTaxRegime(get, found))
	if raw := strings.TrimSpace(get(model.FieldMainActivityCNAE)); raw != "" {
		code, ok := tenancy.NormalizeMainActivityCNAE(raw)
		if !ok {
			found.fail(model.FieldMainActivityCNAE, model.CodeInvalidFormat,
				"O CNAE principal deve ter 7 dígitos.")
		} else {
			out.Set(model.FieldMainActivityCNAE, code)
		}
	}
	normalizeAddress(get, out, found)
	out.Set(model.FieldStatus, normalizeStatus(get, tenancy.CompanyStatusActive, tenancy.ValidCompanyStatus,
		tenancy.CompanyStatuses(), found))
}

func addressJSON(r Record) json.RawMessage {
	address := map[string]*string{}
	for _, part := range addressFields {
		address[part.name] = r.Text(part.field)
	}
	address["state"] = r.Text(model.FieldAddressState)
	address["postal_code"] = r.Text(model.FieldAddressPostalCode)
	body, err := json.Marshal(address)
	if err != nil {
		return json.RawMessage("{}")
	}
	return body
}

type companyRow struct {
	StagingID        uuid.UUID       `json:"staging_id"`
	RawID            uuid.UUID       `json:"raw_id"`
	RecID            uuid.UUID       `json:"rec_id"`
	Payload          json.RawMessage `json:"payload"`
	PayloadHash      string          `json:"payload_hash"`
	NaturalKey       string          `json:"natural_key"`
	TableIndex       int             `json:"table_index"`
	RowNumber        int             `json:"row_number"`
	LegalName        string          `json:"legal_name"`
	TradeName        *string         `json:"trade_name"`
	TaxID            string          `json:"tax_id"`
	TaxRegime        string          `json:"tax_regime"`
	MainActivityCNAE *string         `json:"main_activity_cnae"`
	Address          json.RawMessage `json:"address"`
	Status           string          `json:"status"`
}

const promoteCompaniesSQL = `
WITH input AS (
	SELECT * FROM jsonb_to_recordset($1::jsonb) AS x(staging_id uuid, raw_id uuid, rec_id uuid, payload jsonb,
		payload_hash text, natural_key text, table_index int, row_number int, legal_name text, trade_name text,
		tax_id text, tax_regime text, main_activity_cnae text, address jsonb, status text)
), ins AS (
	INSERT INTO companies (id, client_id, legal_name, trade_name, tax_id, tax_regime, main_activity_cnae,
		address, status, created_by)
	SELECT x.rec_id, $2, x.legal_name, x.trade_name, x.tax_id, x.tax_regime, x.main_activity_cnae,
		x.address, x.status, $3
	FROM input x
	ON CONFLICT DO NOTHING
	RETURNING id
), raw AS (
	INSERT INTO raw_records (id, client_id, source_kind, ingestion_id, provider_key, record_type, external_id,
		payload, payload_hash, created_by)
	SELECT x.raw_id, $2, 'file', $4, 'file', 'company', x.natural_key, x.payload, x.payload_hash, $3
	FROM input x JOIN ins ON ins.id = x.rec_id
), logs AS (
	INSERT INTO activity_logs (client_id, actor_user_id, actor_type, action, entity_type, entity_id, after,
		ip, user_agent, request_id)
	SELECT $2, $3, $5, 'companies.imported', 'company', x.rec_id::text,
		jsonb_build_object('ingestion_id', $4::uuid, 'file_name', $6::text, 'table_index', x.table_index,
			'row_number', x.row_number, 'raw_record_id', x.raw_id, 'source_record_id', x.natural_key,
			'legal_name', x.legal_name, 'tax_id', x.tax_id, 'tax_regime', x.tax_regime, 'status', x.status),
		$7::inet, $8, $9
	FROM input x JOIN ins ON ins.id = x.rec_id
), upd AS (
	UPDATE staging_records s SET promoted_entity_type = 'company', promoted_entity_id = x.rec_id,
		raw_record_id = x.raw_id
	FROM input x JOIN ins ON ins.id = x.rec_id
	WHERE s.id = x.staging_id
)
SELECT id FROM ins`

func promoteCompanies(ctx context.Context, tx pgx.Tx, in Promotion) ([]uuid.UUID, error) {
	rows := make([]companyRow, 0, len(in.Items))
	for _, item := range in.Items {
		rows = append(rows, companyRow{
			StagingID: item.StagingID, RawID: item.RawID, RecID: item.RecID,
			Payload: json.RawMessage(item.Payload), PayloadHash: item.PayloadHash, NaturalKey: item.NaturalKey,
			TableIndex: item.TableIndex, RowNumber: item.RowNumber,
			LegalName:        item.Record.Get(model.FieldLegalName),
			TradeName:        item.Record.Text(model.FieldTradeName),
			TaxID:            item.Record.Get(model.FieldTaxID),
			TaxRegime:        item.Record.Get(model.FieldTaxRegime),
			MainActivityCNAE: item.Record.Text(model.FieldMainActivityCNAE),
			Address:          addressJSON(item.Record),
			Status:           item.Record.Get(model.FieldStatus),
		})
	}
	body, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	return collect(tx.Query(ctx, promoteCompaniesSQL, string(body), in.ClientID, in.UserID, in.IngestionID,
		in.ActorType, in.FileName, in.IP, in.UserAgent, in.RequestID))
}

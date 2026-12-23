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

const maxNotesLength = 5000

type contactValue struct {
	Name  string  `json:"name"`
	Role  *string `json:"role"`
	Email *string `json:"email"`
	Phone *string `json:"phone"`
}

var clientsDescriptor = &Descriptor{
	target:       model.TargetClients,
	label:        "Clientes",
	recordType:   "client",
	permission:   "clients.write",
	unrestricted: true,
	specs: []fieldSpec{
		{key: model.FieldLegalName, label: "Razão social", required: true,
			description: "Razão social do cliente, como consta no cadastro federal.",
			synonyms: []string{"razao social", "razao", "legal name", "nome", "nome do cliente", "cliente",
				"razao social do cliente"}},
		{key: model.FieldTradeName, label: "Nome fantasia",
			description: "Nome fantasia ou nome comercial. Fica em branco quando a coluna não é informada.",
			synonyms:    []string{"nome fantasia", "fantasia", "trade name", "nome comercial"}},
		{key: model.FieldTaxID, label: "CNPJ", required: true,
			description: "CNPJ do cliente, numérico ou alfanumérico, com dígitos verificadores corretos.",
			synonyms:    []string{"cnpj", "cnpj do cliente", "documento", "tax id", "cpf cnpj"}},
		{key: model.FieldStatus, label: "Situação",
			description: "active, onboarding, suspended ou archived. Sem coluna, o cliente nasce em implantação.",
			synonyms:    []string{"situacao", "status", "situacao do cliente"}},
		{key: model.FieldNotes, label: "Observações",
			description: "Texto livre de observações do relacionamento.",
			synonyms:    []string{"observacoes", "observacao", "notas", "obs", "anotacoes"}},
		{key: model.FieldContactName, label: "Contato: nome",
			description: "Nome do contato principal. Cargo, e-mail e telefone só são lidos junto com ele.",
			synonyms:    []string{"contato", "nome do contato", "responsavel", "nome contato"}},
		{key: model.FieldContactRole, label: "Contato: cargo",
			description: "Cargo ou função do contato.",
			synonyms:    []string{"cargo", "funcao", "cargo do contato"}},
		{key: model.FieldContactEmail, label: "Contato: e-mail",
			description: "E-mail do contato.",
			synonyms:    []string{"email", "e mail", "email do contato", "e mail do contato"}},
		{key: model.FieldContactPhone, label: "Contato: telefone",
			description: "Telefone do contato, de 8 a 15 dígitos.",
			synonyms:    []string{"telefone", "fone", "celular", "telefone do contato"}},
	},
	extraCheck:   checkClientMapping,
	normalizeRow: normalizeClient,
	naturalKey:   func(r Record) string { return "cnpj:" + r.Get(model.FieldTaxID) },
	existing:     existingByTaxID("clients"),
	promote:      promoteClients,
}

func checkClientMapping(m model.Mapping, found *issues) {
	if _, ok := m.Columns[model.FieldContactName]; ok {
		return
	}
	for _, field := range []model.Field{model.FieldContactRole, model.FieldContactEmail, model.FieldContactPhone} {
		if _, ok := m.Columns[field]; ok {
			found.fail(model.FieldContactName, model.CodeRequired,
				"Para importar cargo, e-mail ou telefone de contato é preciso mapear também a coluna de nome do contato.")
			return
		}
	}
}

func normalizeName(get func(model.Field) string, field model.Field, label string, found *issues) string {
	name := normalize.CleanText(get(field), tenancy.MaxNameLength*4)
	switch {
	case name == "":
		found.fail(field, model.CodeRequired, "Falta a %s da linha.", label)
	case utf8.RuneCountInString(name) > tenancy.MaxNameLength:
		found.fail(field, model.CodeTooLong, "A %s passa de %d caracteres.", label, tenancy.MaxNameLength)
	}
	return name
}

func normalizeCNPJ(get func(model.Field) string, field model.Field, found *issues) string {
	raw := get(field)
	if strings.TrimSpace(raw) == "" {
		found.fail(field, model.CodeRequired, "Falta o CNPJ da linha.")
		return ""
	}
	taxID := tenancy.NormalizeTaxID(raw)
	if !tenancy.ValidCNPJ(taxID) {
		found.fail(field, model.CodeInvalidTaxID,
			"O CNPJ da linha não é válido (14 posições, numérico ou alfanumérico, com dígitos verificadores corretos).")
		return ""
	}
	return taxID
}

func normalizeContact(get func(model.Field) string, found *issues) string {
	name := normalize.CleanText(get(model.FieldContactName), tenancy.MaxContactName*4)
	role := normalize.CleanText(get(model.FieldContactRole), tenancy.MaxContactRole*4)
	email := strings.TrimSpace(get(model.FieldContactEmail))
	phone := strings.TrimSpace(get(model.FieldContactPhone))
	if name == "" {
		if role != "" || email != "" || phone != "" {
			found.fail(model.FieldContactName, model.CodeRequired,
				"A linha traz cargo, e-mail ou telefone de contato sem o nome do contato.")
		}
		return ""
	}
	contact := contactValue{Name: name}
	if utf8.RuneCountInString(name) > tenancy.MaxContactName {
		found.fail(model.FieldContactName, model.CodeTooLong,
			"O nome do contato passa de %d caracteres.", tenancy.MaxContactName)
	}
	if role != "" {
		if utf8.RuneCountInString(role) > tenancy.MaxContactRole {
			found.fail(model.FieldContactRole, model.CodeTooLong,
				"O cargo do contato passa de %d caracteres.", tenancy.MaxContactRole)
		}
		contact.Role = &role
	}
	if email != "" {
		lowered := strings.ToLower(email)
		if !tenancy.ValidContactEmail(email) {
			found.fail(model.FieldContactEmail, model.CodeInvalidFormat, "O e-mail do contato é inválido.")
		} else {
			contact.Email = &lowered
		}
	}
	if phone != "" {
		if !tenancy.ValidContactPhone(phone) {
			found.fail(model.FieldContactPhone, model.CodeInvalidFormat,
				"O telefone do contato deve ter de 8 a 15 dígitos.")
		} else {
			contact.Phone = &phone
		}
	}
	body, err := json.Marshal([]contactValue{contact})
	if err != nil {
		return ""
	}
	return string(body)
}

func normalizeStatus(get func(model.Field) string, fallback string, valid func(string) bool,
	allowed []string, found *issues) string {
	raw := strings.TrimSpace(get(model.FieldStatus))
	if raw == "" {
		return fallback
	}
	status := strings.ToLower(strings.ReplaceAll(raw, " ", "_"))
	if !valid(status) {
		found.fail(model.FieldStatus, model.CodeInvalidValue,
			"A situação %q não é aceita; use uma de: %s.", raw, strings.Join(allowed, ", "))
		return fallback
	}
	return status
}

func normalizeClient(get func(model.Field) string, _ model.Mapping, _ Options, out *Record, found *issues) {
	out.Set(model.FieldLegalName, normalizeName(get, model.FieldLegalName, "razão social", found))
	out.Set(model.FieldTaxID, normalizeCNPJ(get, model.FieldTaxID, found))
	out.Set(model.FieldTradeName, normalize.CleanText(get(model.FieldTradeName), tenancy.MaxNameLength))
	out.Set(model.FieldNotes, normalize.CleanText(get(model.FieldNotes), maxNotesLength))
	out.Set(model.FieldStatus, normalizeStatus(get, tenancy.ClientStatusDefault, tenancy.ValidClientStatus,
		tenancy.ClientStatuses(), found))
	out.Set(fieldContacts, normalizeContact(get, found))
}

func existingByTaxID(table string) func(ctx context.Context, tx pgx.Tx, in Lookup) (map[string]uuid.UUID, error) {
	return func(ctx context.Context, tx pgx.Tx, in Lookup) (map[string]uuid.UUID, error) {
		taxIDs := make([]string, 0, len(in.Keys))
		for _, key := range in.Keys {
			taxIDs = append(taxIDs, strings.TrimPrefix(key, "cnpj:"))
		}
		rows, err := tx.Query(ctx,
			`SELECT tax_id, id FROM `+table+` WHERE deleted_at IS NULL AND tax_id = ANY($1)`, taxIDs)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		found := map[string]uuid.UUID{}
		for rows.Next() {
			var taxID string
			var id uuid.UUID
			if err := rows.Scan(&taxID, &id); err != nil {
				return nil, err
			}
			found["cnpj:"+taxID] = id
		}
		return found, rows.Err()
	}
}

type clientRow struct {
	StagingID   uuid.UUID       `json:"staging_id"`
	RawID       uuid.UUID       `json:"raw_id"`
	RecID       uuid.UUID       `json:"rec_id"`
	Payload     json.RawMessage `json:"payload"`
	PayloadHash string          `json:"payload_hash"`
	NaturalKey  string          `json:"natural_key"`
	TableIndex  int             `json:"table_index"`
	RowNumber   int             `json:"row_number"`
	LegalName   string          `json:"legal_name"`
	TradeName   *string         `json:"trade_name"`
	TaxID       string          `json:"tax_id"`
	Status      string          `json:"status"`
	Contacts    json.RawMessage `json:"contacts"`
	Notes       *string         `json:"notes"`
}

const promoteClientsSQL = `
WITH input AS (
	SELECT * FROM jsonb_to_recordset($1::jsonb) AS x(staging_id uuid, raw_id uuid, rec_id uuid, payload jsonb,
		payload_hash text, natural_key text, table_index int, row_number int, legal_name text, trade_name text,
		tax_id text, status text, contacts jsonb, notes text)
), ins AS (
	INSERT INTO clients (id, legal_name, trade_name, tax_id, status, onboarded_at, contacts, notes, created_by)
	SELECT x.rec_id, x.legal_name, x.trade_name, x.tax_id, x.status,
		CASE WHEN x.status = 'active' THEN now() END, x.contacts, x.notes, $3
	FROM input x
	ON CONFLICT DO NOTHING
	RETURNING id
), raw AS (
	INSERT INTO raw_records (id, client_id, source_kind, ingestion_id, provider_key, record_type, external_id,
		payload, payload_hash, created_by)
	SELECT x.raw_id, $2, 'file', $4, 'file', 'client', x.natural_key, x.payload, x.payload_hash, $3
	FROM input x JOIN ins ON ins.id = x.rec_id
), logs AS (
	INSERT INTO activity_logs (client_id, actor_user_id, actor_type, action, entity_type, entity_id, after,
		ip, user_agent, request_id)
	SELECT x.rec_id, $3, $5, 'clients.imported', 'client', x.rec_id::text,
		jsonb_build_object('ingestion_id', $4::uuid, 'file_name', $6::text, 'table_index', x.table_index,
			'row_number', x.row_number, 'raw_record_id', x.raw_id, 'source_record_id', x.natural_key,
			'legal_name', x.legal_name, 'tax_id', x.tax_id, 'status', x.status),
		$7::inet, $8, $9
	FROM input x JOIN ins ON ins.id = x.rec_id
), upd AS (
	UPDATE staging_records s SET promoted_entity_type = 'client', promoted_entity_id = x.rec_id,
		raw_record_id = x.raw_id
	FROM input x JOIN ins ON ins.id = x.rec_id
	WHERE s.id = x.staging_id
)
SELECT id FROM ins`

func promoteClients(ctx context.Context, tx pgx.Tx, in Promotion) ([]uuid.UUID, error) {
	rows := make([]clientRow, 0, len(in.Items))
	for _, item := range in.Items {
		contacts := json.RawMessage("[]")
		if raw := item.Record.Get(fieldContacts); raw != "" {
			contacts = json.RawMessage(raw)
		}
		rows = append(rows, clientRow{
			StagingID: item.StagingID, RawID: item.RawID, RecID: item.RecID,
			Payload: json.RawMessage(item.Payload), PayloadHash: item.PayloadHash, NaturalKey: item.NaturalKey,
			TableIndex: item.TableIndex, RowNumber: item.RowNumber,
			LegalName: item.Record.Get(model.FieldLegalName),
			TradeName: item.Record.Text(model.FieldTradeName),
			TaxID:     item.Record.Get(model.FieldTaxID),
			Status:    item.Record.Get(model.FieldStatus),
			Contacts:  contacts,
			Notes:     item.Record.Text(model.FieldNotes),
		})
	}
	body, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	return collect(tx.Query(ctx, promoteClientsSQL, string(body), in.ClientID, in.UserID, in.IngestionID,
		in.ActorType, in.FileName, in.IP, in.UserAgent, in.RequestID))
}

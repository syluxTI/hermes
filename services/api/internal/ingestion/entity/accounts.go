package entity

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/accounts"
	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/normalize"
)

var kindWords = map[string]string{
	"bank_account":             "bank_account",
	"conta bancaria":           "bank_account",
	"conta corrente":           "bank_account",
	"banco":                    "bank_account",
	"payment_gateway":          "payment_gateway",
	"gateway":                  "payment_gateway",
	"gateway de pagamento":     "payment_gateway",
	"acquirer":                 "acquirer",
	"adquirente":               "acquirer",
	"wallet":                   "wallet",
	"carteira":                 "wallet",
	"carteira digital":         "wallet",
	"internal":                 "internal",
	"interna":                  "internal",
	"conta interna":            "internal",
	"caixa":                    "internal",
	"conta de pagamento":       "payment_gateway",
	"instituicao de pagamento": "payment_gateway",
}

var accountsDescriptor = &Descriptor{
	target:     model.TargetFinancialAccounts,
	label:      "Contas financeiras",
	recordType: "financial_account",
	permission: "accounts.write",
	specs: []fieldSpec{
		{key: model.FieldCompanyTaxID, label: "CNPJ da empresa",
			description: "CNPJ da empresa dona da conta. Sem coluna, vale a empresa escolhida no envio.",
			synonyms: []string{"cnpj da empresa", "cnpj empresa", "empresa", "cnpj", "documento da empresa",
				"cnpj do estabelecimento"}},
		{key: model.FieldAccountKind, label: "Tipo de conta", required: true,
			defaultedBy: func(m model.Mapping) bool { return strings.TrimSpace(m.DefaultKind) != "" },
			description: "bank_account, payment_gateway, acquirer, wallet ou internal. Sem coluna, vale o tipo " +
				"padrão escolhido no mapeamento; o tipo nunca é presumido pelo sistema.",
			synonyms: []string{"tipo", "tipo de conta", "natureza", "kind", "tipo da conta"}},
		{key: model.FieldDisplayName, label: "Nome da conta", required: true,
			description: "Nome pelo qual a conta aparece nas telas.",
			synonyms:    []string{"nome da conta", "apelido", "conta", "nome", "display name", "descricao da conta"}},
		{key: model.FieldInstitutionName, label: "Instituição", required: true,
			description: "Nome do banco, adquirente, gateway ou carteira.",
			synonyms: []string{"instituicao", "nome da instituicao", "banco", "institution", "adquirente",
				"gateway", "bandeira"}},
		{key: model.FieldInstitutionCode, label: "Código da instituição",
			description: "Código do banco ou da instituição, até 20 caracteres.",
			synonyms: []string{"codigo do banco", "codigo da instituicao", "codigo", "ispb", "numero do banco",
				"cod banco"}},
		{key: model.FieldBranch, label: "Agência",
			description: "Agência ou filial, até 20 caracteres.",
			synonyms:    []string{"agencia", "branch", "agencia numero", "ag"}},
		{key: model.FieldAccountNumber, label: "Número da conta",
			description: "Número da conta. É cifrado antes de entrar no staging; só o mascarado é devolvido.",
			synonyms: []string{"numero da conta", "conta numero", "numero", "account number", "nr conta",
				"numero da conta corrente"}},
		{key: model.FieldCurrency, label: "Moeda",
			description: "Código ISO 4217 de três letras. Sem coluna, vale a moeda padrão do mapeamento ou BRL.",
			synonyms:    []string{"moeda", "currency", "codigo da moeda"}},
		{key: model.FieldOpeningBalance, label: "Saldo inicial",
			description: "Saldo inicial da conta. Exige também a data do saldo inicial.",
			synonyms:    []string{"saldo inicial", "saldo", "opening balance", "saldo de abertura"}},
		{key: model.FieldOpeningBalanceDate, label: "Data do saldo inicial",
			description: "Data a que o saldo inicial se refere. Exige também o saldo inicial.",
			synonyms: []string{"data do saldo", "data do saldo inicial", "data saldo", "opening balance date",
				"data de abertura"}},
		{key: model.FieldStatus, label: "Situação",
			description: "active, inactive ou closed. Sem coluna, a conta nasce ativa.",
			synonyms:    []string{"situacao", "status", "situacao da conta"}},
	},
	sensitive:    []model.Field{model.FieldAccountNumber},
	redact:       func(_ model.Field, cell string) string { return accounts.MaskAccountNumber(cell) },
	normalizeRow: normalizeAccount,
	extraCheck:   checkAccountMapping,
	naturalKey:   accountNaturalKey,
	resolve:      resolveAccountCompanies,
	existing:     existingAccounts,
	promote:      promoteAccounts,
}

func checkAccountMapping(m model.Mapping, found *issues) {
	if kind := strings.TrimSpace(m.DefaultKind); kind != "" && !accounts.ValidKind(kind) {
		found.fail(model.FieldAccountKind, model.CodeInvalidValue,
			"O tipo padrão %q não é um tipo de conta conhecido; use um de: %s.",
			kind, strings.Join(accounts.Kinds, ", "))
	}
	if code := strings.TrimSpace(m.DefaultCurrency); code != "" {
		if _, ok := accounts.NormalizeCurrency(code); !ok {
			found.fail(model.FieldCurrency, model.CodeInvalidCurrency,
				"A moeda padrão %q não é um código ISO 4217 de três letras.", code)
		}
	}
	_, hasBalance := m.Columns[model.FieldOpeningBalance]
	_, hasDate := m.Columns[model.FieldOpeningBalanceDate]
	if hasBalance != hasDate {
		found.fail(model.FieldOpeningBalance, normalize.CodeInvalidMapping,
			"Saldo inicial e data do saldo inicial só podem ser importados juntos: mapeie as duas colunas ou nenhuma.")
	}
}

func normalizeAccountKind(get func(model.Field) string, m model.Mapping, found *issues) string {
	raw := strings.TrimSpace(get(model.FieldAccountKind))
	if raw == "" {
		fallback := strings.TrimSpace(m.DefaultKind)
		if fallback == "" || !accounts.ValidKind(fallback) {
			found.fail(model.FieldAccountKind, model.CodeRequired,
				"Falta o tipo da conta: mapeie a coluna de tipo ou escolha o tipo padrão no mapeamento.")
			return ""
		}
		return fallback
	}
	kind, ok := kindWords[normalize.Key(raw)]
	if !ok || !accounts.ValidKind(kind) {
		found.fail(model.FieldAccountKind, model.CodeInvalidValue,
			"O tipo de conta %q não é conhecido; use um de: %s.", raw, strings.Join(accounts.Kinds, ", "))
		return ""
	}
	return kind
}

func normalizeShortCode(get func(model.Field) string, field model.Field, label string, out *Record, found *issues) {
	raw := strings.TrimSpace(normalize.CleanText(get(field), 80))
	if raw == "" {
		return
	}
	if !accounts.ValidShortCode(raw) {
		found.fail(field, model.CodeInvalidFormat,
			"%s aceita até 20 caracteres entre letras, dígitos, espaço, ponto, hífen e barra.", label)
		return
	}
	out.Set(field, raw)
}

func normalizeAccountNumber(get func(model.Field) string, opts Options, out *Record, found *issues) {
	raw := strings.TrimSpace(get(model.FieldAccountNumber))
	if raw == "" {
		return
	}
	if !accounts.ValidAccountNumber(raw) {
		found.fail(model.FieldAccountNumber, model.CodeInvalidFormat,
			"O número da conta aceita até 34 caracteres entre letras, dígitos, espaço, ponto, hífen e barra.")
		return
	}
	if opts.Sealer == nil {
		found.fail(model.FieldAccountNumber, model.CodeInvalidValue,
			"O número da conta não pôde ser cifrado neste ambiente e por isso não foi lido. "+
				"Importe sem a coluna de número ou acione o suporte.")
		return
	}
	encrypted, err := opts.Sealer.Seal([]byte(raw))
	if err != nil {
		found.fail(model.FieldAccountNumber, model.CodeInvalidValue,
			"O número da conta não pôde ser cifrado e por isso não foi lido.")
		return
	}
	out.Set(model.FieldAccountNumber, accounts.MaskAccountNumber(raw))
	out.seal(model.FieldAccountNumber, encrypted)
}

func normalizeOpeningBalance(get func(model.Field) string, m model.Mapping, out *Record, found *issues) {
	rawBalance := strings.TrimSpace(get(model.FieldOpeningBalance))
	rawDate := strings.TrimSpace(get(model.FieldOpeningBalanceDate))
	if rawBalance == "" && rawDate == "" {
		return
	}
	if rawBalance == "" || rawDate == "" {
		found.fail(model.FieldOpeningBalance, model.CodeRequired,
			"Saldo inicial e data do saldo inicial andam juntos: a linha traz só um dos dois.")
		return
	}
	value, err := normalize.ParseDecimal(rawBalance, m.DecimalStyle)
	if err != nil {
		found.fail(model.FieldOpeningBalance, model.CodeInvalidAmount,
			"O saldo inicial %q não é um valor numérico legível.", rawBalance)
		return
	}
	text := value.String()
	if !accounts.ValidBalance(text) {
		found.fail(model.FieldOpeningBalance, model.CodeOutOfRange,
			"O saldo inicial passa do limite aceito (14 dígitos inteiros e 6 decimais).")
		return
	}
	at, _, err := normalize.ParseDate(rawDate, m.DateFormat, time.UTC)
	if err != nil {
		found.fail(model.FieldOpeningBalanceDate, model.CodeInvalidDate,
			"A data do saldo inicial %q não é uma data legível.", rawDate)
		return
	}
	out.Set(model.FieldOpeningBalance, text)
	out.Set(model.FieldOpeningBalanceDate, at.Format("2006-01-02"))
}

func normalizeAccount(get func(model.Field) string, m model.Mapping, opts Options, out *Record, found *issues) {
	taxID := strings.TrimSpace(get(model.FieldCompanyTaxID))
	if taxID == "" {
		if opts.CompanyTaxID == "" {
			found.fail(model.FieldCompanyTaxID, model.CodeRequired,
				"Falta o CNPJ da empresa dona da conta.")
		}
		out.Set(model.FieldCompanyTaxID, opts.CompanyTaxID)
	} else {
		out.Set(model.FieldCompanyTaxID, normalizeCNPJ(get, model.FieldCompanyTaxID, found))
	}
	out.Set(model.FieldAccountKind, normalizeAccountKind(get, m, found))

	displayName := normalize.CleanText(get(model.FieldDisplayName), accounts.MaxDisplayName*4)
	switch {
	case displayName == "":
		found.fail(model.FieldDisplayName, model.CodeRequired, "Falta o nome da conta.")
	case utf8.RuneCountInString(displayName) > accounts.MaxDisplayName:
		found.fail(model.FieldDisplayName, model.CodeTooLong,
			"O nome da conta passa de %d caracteres.", accounts.MaxDisplayName)
	default:
		out.Set(model.FieldDisplayName, displayName)
	}

	institution := normalize.CleanText(get(model.FieldInstitutionName), accounts.MaxInstitutionName*4)
	switch {
	case institution == "":
		found.fail(model.FieldInstitutionName, model.CodeRequired, "Falta a instituição da conta.")
	case utf8.RuneCountInString(institution) > accounts.MaxInstitutionName:
		found.fail(model.FieldInstitutionName, model.CodeTooLong,
			"O nome da instituição passa de %d caracteres.", accounts.MaxInstitutionName)
	default:
		out.Set(model.FieldInstitutionName, institution)
	}

	normalizeShortCode(get, model.FieldInstitutionCode, "O código da instituição", out, found)
	normalizeShortCode(get, model.FieldBranch, "A agência", out, found)
	normalizeAccountNumber(get, opts, out, found)
	normalizeOpeningBalance(get, m, out, found)

	currency := strings.TrimSpace(get(model.FieldCurrency))
	if currency == "" {
		currency = strings.TrimSpace(m.DefaultCurrency)
	}
	if currency == "" {
		currency = accounts.DefaultCurrency
	}
	code, ok := accounts.NormalizeCurrency(currency)
	if !ok {
		found.fail(model.FieldCurrency, model.CodeInvalidCurrency,
			"A moeda %q não é um código ISO 4217 de três letras.", currency)
	} else {
		out.Set(model.FieldCurrency, code)
	}

	out.Set(model.FieldStatus, normalizeStatus(get, accounts.DefaultStatus, accounts.ValidStatus,
		accounts.Statuses, found))
}

func accountKeyOf(companyTaxID, kind, institution, branch, masked string) string {
	return strings.Join([]string{"acct:" + companyTaxID, kind, normalize.Key(institution), branch, masked}, "|")
}

func accountNaturalKey(r Record) string {
	return accountKeyOf(r.Get(model.FieldCompanyTaxID), r.Get(model.FieldAccountKind),
		r.Get(model.FieldInstitutionName), r.Get(model.FieldBranch), r.Get(model.FieldAccountNumber))
}

func resolveAccountCompanies(ctx context.Context, tx pgx.Tx, in Lookup, records []*Record) ([][]model.Issue, error) {
	out := make([][]model.Issue, len(records))
	wanted := map[string]bool{}
	for _, record := range records {
		if taxID := record.Get(model.FieldCompanyTaxID); taxID != "" {
			wanted[taxID] = true
		}
	}
	if len(wanted) == 0 {
		return out, nil
	}
	taxIDs := make([]string, 0, len(wanted))
	for taxID := range wanted {
		taxIDs = append(taxIDs, taxID)
	}
	rows, err := tx.Query(ctx,
		`SELECT tax_id, id FROM companies WHERE client_id = $1 AND deleted_at IS NULL AND tax_id = ANY($2)`,
		in.ClientID, taxIDs)
	if err != nil {
		return nil, err
	}
	byTaxID := map[string]uuid.UUID{}
	for rows.Next() {
		var taxID string
		var id uuid.UUID
		if err := rows.Scan(&taxID, &id); err != nil {
			rows.Close()
			return nil, err
		}
		byTaxID[taxID] = id
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, record := range records {
		taxID := record.Get(model.FieldCompanyTaxID)
		if taxID == "" {
			continue
		}
		id, ok := byTaxID[taxID]
		if !ok {
			out[i] = []model.Issue{{Field: model.FieldCompanyTaxID, Code: model.CodeNotFound,
				Severity: model.SeverityError,
				Message: "Não há empresa com o CNPJ " + taxID +
					" na carteira deste cliente. Cadastre a empresa antes de importar a conta."}}
			continue
		}
		record.Set(fieldCompanyID, id.String())
	}
	return out, nil
}

func existingAccounts(ctx context.Context, tx pgx.Tx, in Lookup) (map[string]uuid.UUID, error) {
	rows, err := tx.Query(ctx,
		`SELECT co.tax_id, a.kind, a.institution_name, coalesce(a.branch, ''),
			coalesce(a.account_number_masked, ''), a.id
		 FROM financial_accounts a JOIN companies co ON co.id = a.company_id
		 WHERE a.client_id = $1 AND a.deleted_at IS NULL`, in.ClientID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	wanted := make(map[string]bool, len(in.Keys))
	for _, key := range in.Keys {
		wanted[key] = true
	}
	found := map[string]uuid.UUID{}
	for rows.Next() {
		var taxID, kind, institution, branch, masked string
		var id uuid.UUID
		if err := rows.Scan(&taxID, &kind, &institution, &branch, &masked, &id); err != nil {
			return nil, err
		}
		key := accountKeyOf(taxID, kind, institution, branch, masked)
		if wanted[key] {
			found[key] = id
		}
	}
	return found, rows.Err()
}

type accountRow struct {
	StagingID          uuid.UUID       `json:"staging_id"`
	RawID              uuid.UUID       `json:"raw_id"`
	RecID              uuid.UUID       `json:"rec_id"`
	Payload            json.RawMessage `json:"payload"`
	PayloadHash        string          `json:"payload_hash"`
	NaturalKey         string          `json:"natural_key"`
	TableIndex         int             `json:"table_index"`
	RowNumber          int             `json:"row_number"`
	CompanyID          uuid.UUID       `json:"company_id"`
	Kind               string          `json:"kind"`
	DisplayName        string          `json:"display_name"`
	InstitutionName    string          `json:"institution_name"`
	InstitutionCode    *string         `json:"institution_code"`
	Branch             *string         `json:"branch"`
	NumberMasked       *string         `json:"number_masked"`
	NumberEncrypted    *string         `json:"number_encrypted"`
	Currency           string          `json:"currency"`
	OpeningBalance     *string         `json:"opening_balance"`
	OpeningBalanceDate *string         `json:"opening_balance_date"`
	Status             string          `json:"status"`
}

const accountsLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended('hermes.entity:financial_accounts:' || $1::text, 0))`

const promoteAccountsSQL = `
WITH input AS (
	SELECT * FROM jsonb_to_recordset($1::jsonb) AS x(staging_id uuid, raw_id uuid, rec_id uuid, payload jsonb,
		payload_hash text, natural_key text, table_index int, row_number int, company_id uuid, kind text,
		display_name text, institution_name text, institution_code text, branch text, number_masked text,
		number_encrypted text, currency text, opening_balance text, opening_balance_date text, status text)
), ins AS (
	INSERT INTO financial_accounts (id, client_id, company_id, kind, display_name, institution_name,
		institution_code, branch, account_number_masked, account_number_encrypted, currency, opening_balance,
		opening_balance_date, status, created_by)
	SELECT x.rec_id, $2, x.company_id, x.kind, x.display_name, x.institution_name, x.institution_code, x.branch,
		x.number_masked, decode(x.number_encrypted, 'hex'), x.currency, x.opening_balance::numeric,
		x.opening_balance_date::date, x.status, $3
	FROM input x
	WHERE EXISTS (
		SELECT 1 FROM companies co
		 WHERE co.id = x.company_id AND co.client_id = $2 AND co.deleted_at IS NULL
	) AND NOT EXISTS (
		SELECT 1 FROM financial_accounts a
		 WHERE a.client_id = $2 AND a.company_id = x.company_id AND a.deleted_at IS NULL
		   AND a.kind = x.kind AND a.institution_name = x.institution_name
		   AND coalesce(a.branch, '') = coalesce(x.branch, '')
		   AND coalesce(a.account_number_masked, '') = coalesce(x.number_masked, '')
	)
	RETURNING id
), raw AS (
	INSERT INTO raw_records (id, client_id, source_kind, ingestion_id, provider_key, record_type, external_id,
		payload, payload_hash, created_by)
	SELECT x.raw_id, $2, 'file', $4, 'file', 'financial_account', x.natural_key, x.payload, x.payload_hash, $3
	FROM input x JOIN ins ON ins.id = x.rec_id
), logs AS (
	INSERT INTO activity_logs (client_id, actor_user_id, actor_type, action, entity_type, entity_id, after,
		ip, user_agent, request_id)
	SELECT $2, $3, $5, 'financial_accounts.imported', 'financial_account', x.rec_id::text,
		jsonb_build_object('ingestion_id', $4::uuid, 'file_name', $6::text, 'table_index', x.table_index,
			'row_number', x.row_number, 'raw_record_id', x.raw_id, 'source_record_id', x.natural_key,
			'company_id', x.company_id, 'display_name', x.display_name, 'institution_name', x.institution_name,
			'account_number_masked', x.number_masked, 'currency', x.currency, 'status', x.status),
		$7::inet, $8, $9
	FROM input x JOIN ins ON ins.id = x.rec_id
), upd AS (
	UPDATE staging_records s SET promoted_entity_type = 'financial_account', promoted_entity_id = x.rec_id,
		raw_record_id = x.raw_id
	FROM input x JOIN ins ON ins.id = x.rec_id
	WHERE s.id = x.staging_id
)
SELECT id FROM ins`

func promoteAccounts(ctx context.Context, tx pgx.Tx, in Promotion) ([]uuid.UUID, error) {
	if _, err := tx.Exec(ctx, accountsLockSQL, in.ClientID.String()); err != nil {
		return nil, err
	}
	rows := make([]accountRow, 0, len(in.Items))
	for _, item := range in.Items {
		companyID, err := uuid.Parse(item.Record.Get(fieldCompanyID))
		if err != nil {
			return nil, err
		}
		row := accountRow{
			StagingID: item.StagingID, RawID: item.RawID, RecID: item.RecID,
			Payload: json.RawMessage(item.Payload), PayloadHash: item.PayloadHash, NaturalKey: item.NaturalKey,
			TableIndex: item.TableIndex, RowNumber: item.RowNumber,
			CompanyID:          companyID,
			Kind:               item.Record.Get(model.FieldAccountKind),
			DisplayName:        item.Record.Get(model.FieldDisplayName),
			InstitutionName:    item.Record.Get(model.FieldInstitutionName),
			InstitutionCode:    item.Record.Text(model.FieldInstitutionCode),
			Branch:             item.Record.Text(model.FieldBranch),
			NumberMasked:       item.Record.Text(model.FieldAccountNumber),
			Currency:           item.Record.Get(model.FieldCurrency),
			OpeningBalance:     item.Record.Text(model.FieldOpeningBalance),
			OpeningBalanceDate: item.Record.Text(model.FieldOpeningBalanceDate),
			Status:             item.Record.Get(model.FieldStatus),
		}
		if sealed := item.Record.Sealed[model.FieldAccountNumber]; sealed != "" {
			row.NumberEncrypted = &sealed
		}
		rows = append(rows, row)
	}
	body, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	return collect(tx.Query(ctx, promoteAccountsSQL, string(body), in.ClientID, in.UserID, in.IngestionID,
		in.ActorType, in.FileName, in.IP, in.UserAgent, in.RequestID))
}

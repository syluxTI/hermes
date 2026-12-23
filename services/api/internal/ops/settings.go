package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/identity"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

type SettingType string

const (
	SettingDecimal SettingType = "decimal"
	SettingInteger SettingType = "integer"
	SettingText    SettingType = "text"
)

// SettingDef descreve uma chave conhecida de instance_settings. Min e Max são inclusivos; em chaves
// decimais vêm como string decimal, em inteiras como inteiro em string, em texto como comprimento.
type SettingDef struct {
	Key         string
	Type        SettingType
	Group       string
	Label       string
	Description string
	Default     string
	Min         string
	Max         string
	ReadOnly    bool
}

const (
	KeyInstanceName              = "instance.name"
	KeyInstanceTenancy           = "instance.tenancy"
	KeyAmountToleranceAbsolute   = "reconciliation.amount_tolerance_absolute"
	KeyAmountToleranceRelative   = "reconciliation.amount_tolerance_relative"
	KeyDateWindowDays            = "reconciliation.date_window_days"
	KeySettlementWindowDays      = "reconciliation.settlement_window_days"
	KeyAutoMatchConfidence       = "reconciliation.auto_match_confidence"
	KeyReviewConfidenceFloor     = "reconciliation.review_confidence_floor"
	KeyMaterialDifference        = "reconciliation.material_difference"
	KeyIngestionOCRMinConfidence = "ingestion.ocr_min_confidence"
	KeyIngestionIdentityTol      = "ingestion.identity_tolerance"
	KeyIngestionPreviewRows      = "ingestion.preview_rows"
	KeyReportsExpirationDays     = "reports.expiration_days"
	KeyIntegrationsSyncInterval  = "integrations.sync_interval_seconds"
	KeyIntegrationsBackfillDays  = "integrations.backfill_days"
)

// catalog é a única fonte das chaves alteráveis; os padrões repetem os valores semeados nas migrações.
var catalog = []SettingDef{
	{Key: KeyInstanceName, Type: SettingText, Group: "instance", Label: "Nome da instância",
		Description: "Nome exibido na interface e nos relatórios.",
		Default:     "LF Gestão Financeira", Min: "1", Max: "120"},
	{Key: KeyInstanceTenancy, Type: SettingText, Group: "instance", Label: "Modelo de instância",
		Description: "Definido na implantação; não pode ser alterado pela interface.",
		Default:     "single", ReadOnly: true},
	{Key: KeyAmountToleranceAbsolute, Type: SettingDecimal, Group: "reconciliation",
		Label:       "Tolerância absoluta de valor",
		Description: "Diferença máxima de valor, na moeda do lançamento, aceita na conciliação (BR-027).",
		Default:     "0.01", Min: "0", Max: "1000000"},
	{Key: KeyAmountToleranceRelative, Type: SettingDecimal, Group: "reconciliation",
		Label:       "Tolerância relativa de valor",
		Description: "Diferença máxima de valor como fração do valor esperado: 0.0001 equivale a 0,01% (BR-027).",
		Default:     "0.0001", Min: "0", Max: "1"},
	{Key: KeyDateWindowDays, Type: SettingInteger, Group: "reconciliation", Label: "Janela de data do fato (dias)",
		Description: "Distância máxima, em dias, entre as datas do fato de dois registros conciliáveis (BR-027).",
		Default:     "3", Min: "0", Max: "60"},
	{Key: KeySettlementWindowDays, Type: SettingInteger, Group: "reconciliation",
		Label:       "Janela de liquidação (dias)",
		Description: "Distância máxima, em dias, entre o fato e a liquidação correspondente (BR-027).",
		Default:     "7", Min: "0", Max: "90"},
	{Key: KeyAutoMatchConfidence, Type: SettingDecimal, Group: "reconciliation",
		Label:       "Confiança para conciliação automática",
		Description: "Confiança mínima, entre 0 e 1, para conciliar sem revisão quando há candidato único (BR-022). Deve ser maior que o piso de revisão.",
		Default:     "0.90", Min: "0", Max: "1"},
	{Key: KeyReviewConfidenceFloor, Type: SettingDecimal, Group: "reconciliation",
		Label:       "Piso de confiança para ressalva",
		Description: "Abaixo deste valor, entre 0 e 1, o registro aguarda revisão humana (BR-024). Deve ser menor que a confiança de conciliação automática.",
		Default:     "0.70", Min: "0", Max: "1"},
	{Key: KeyMaterialDifference, Type: SettingDecimal, Group: "reconciliation",
		Label:       "Diferença material",
		Description: "Diferença de valor, na moeda do lançamento, a partir da qual uma divergência é tratada como inconsistência crítica, com notificação imediata (BR-030).",
		Default:     "100.00", Min: "0", Max: "1000000000"},
	{Key: KeyIngestionOCRMinConfidence, Type: SettingDecimal, Group: "ingestion",
		Label:       "Confiança mínima de OCR",
		Description: "Confiança mínima, entre 0 e 1, da leitura por OCR. Valor lido por OCR nunca é promovido sem confirmação humana (BR-014).",
		Default:     "0.85", Min: "0", Max: "1"},
	{Key: KeyIngestionIdentityTol, Type: SettingDecimal, Group: "ingestion",
		Label:       "Tolerância da identidade de valores",
		Description: "Diferença máxima aceita na validação da identidade entre os valores de uma linha importada.",
		Default:     "0.01", Min: "0", Max: "1000000"},
	{Key: KeyIngestionPreviewRows, Type: SettingInteger, Group: "ingestion", Label: "Linhas na prévia de importação",
		Description: "Quantidade de linhas de cada tabela exibida na prévia do arquivo.",
		Default:     "50", Min: "10", Max: "500"},
	{Key: KeyReportsExpirationDays, Type: SettingInteger, Group: "reports", Label: "Validade dos relatórios (dias)",
		Description: "Dias em que o arquivo de um relatório gerado permanece disponível para download.",
		Default:     "30", Min: "1", Max: "365"},
	{Key: KeyIntegrationsSyncInterval, Type: SettingInteger, Group: "integrations",
		Label:       "Intervalo padrão de sincronização (segundos)",
		Description: "Intervalo entre sincronizações automáticas de uma conexão que não define o próprio intervalo.",
		Default:     "3600", Min: "300", Max: "604800"},
	{Key: KeyIntegrationsBackfillDays, Type: SettingInteger, Group: "integrations",
		Label:       "Profundidade da primeira sincronização (dias)",
		Description: "Quantos dias para trás a primeira sincronização de uma conexão busca, respeitado o limite que o provedor declara.",
		Default:     "365", Min: "1", Max: "1825"},
	{Key: "audits.amount_tolerance", Type: SettingDecimal, Group: "audits", Label: "Tolerância de valor da auditoria",
		Description: "Diferença máxima, na moeda da cobrança, entre o valor cobrado e o esperado para a cobrança ser considerada regular. Vale para auditorias criadas depois da alteração: cada auditoria guarda os parâmetros com que foi criada (BR-047).",
		Default:     "0.01", Min: "0", Max: "1000000"},
	{Key: "leakage.receipt_grace_days", Type: SettingInteger, Group: "leakage", Label: "Carência de recebimento (dias)",
		Description: "Dias após a venda ou o estorno antes de a falta de recebimento ser tratada como possível vazamento.",
		Default:     "30", Min: "0", Max: "365"},
	{Key: "leakage.recurrence_min_months", Type: SettingInteger, Group: "leakage", Label: "Recorrência mínima de tarifa (meses)",
		Description: "Número mínimo de meses distintos em que a mesma tarifa precisa aparecer para ser apontada como recorrente.",
		Default:     "3", Min: "2", Max: "24"},
	{Key: "leakage.amount_tolerance", Type: SettingDecimal, Group: "leakage", Label: "Tolerância de valor do vazamento",
		Description: "Diferença mínima, na moeda do lançamento, para um valor retido ou uma antecipação inconsistente ser apontado.",
		Default:     "0.01", Min: "0", Max: "1000000"},
	{Key: "ai.max_output_tokens", Type: SettingInteger, Group: "ai", Label: "Limite de tokens de saída por chamada de IA",
		Description: "Máximo de tokens que o provedor de IA pode gerar em uma chamada. Resposta cortada por este limite é rejeitada.",
		Default:     "16000", Min: "1024", Max: "64000"},
	{Key: "ai.request_timeout_seconds", Type: SettingInteger, Group: "ai", Label: "Tempo limite da chamada de IA (segundos)",
		Description: "Tempo máximo de espera por uma chamada ao provedor de IA, incluídas as repetições, antes de ela ser abandonada.",
		Default:     "300", Min: "10", Max: "900"},
	{Key: "ai.monthly_token_budget", Type: SettingInteger, Group: "ai", Label: "Orçamento mensal de tokens de IA por cliente",
		Description: "Total de tokens (entrada e saída) que as análises de um cliente podem consumir no mês. Atingido o total, novos pedidos são recusados. Zero desliga o orçamento.",
		Default:     "2000000", Min: "0", Max: "2000000000"},
	{Key: "ai.price_input_usd_per_mtok", Type: SettingDecimal, Group: "ai", Label: "Preço de entrada da IA (US$ por milhão de tokens)",
		Description: "Preço usado para estimar o custo das chamadas. Deve acompanhar a tabela do provedor para o modelo configurado.",
		Default:     "2.00", Min: "0", Max: "1000"},
	{Key: "ai.price_output_usd_per_mtok", Type: SettingDecimal, Group: "ai", Label: "Preço de saída da IA (US$ por milhão de tokens)",
		Description: "Preço usado para estimar o custo das chamadas. Deve acompanhar a tabela do provedor para o modelo configurado.",
		Default:     "10.00", Min: "0", Max: "1000"},
}

var catalogIndex = func() map[string]SettingDef {
	index := make(map[string]SettingDef, len(catalog))
	for _, def := range catalog {
		index[def.Key] = def
	}
	return index
}()

// Catalog devolve uma cópia do catálogo, na ordem de exibição.
func Catalog() []SettingDef {
	return append([]SettingDef(nil), catalog...)
}

var (
	// ErrUnknownSetting: a chave não está no catálogo nem gravada em instance_settings.
	ErrUnknownSetting = errors.New("configuração desconhecida")
	// ErrSettingType: o valor gravado não corresponde ao tipo pedido.
	ErrSettingType = errors.New("configuração com tipo incompatível")
)

// SettingsError descreve por que um PATCH foi recusado, chave a chave.
type SettingsError struct {
	Detail string
	Fields []httpx.FieldError
}

func (e *SettingsError) Error() string { return e.Detail }

// Settings lê e altera instance_settings. A tabela não tem RLS: a proteção de escrita é a permissão
// settings.write, verificada na rota.
type Settings struct {
	database *db.DB
}

func NewSettings(database *db.DB) *Settings {
	return &Settings{database: database}
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// rawSetting devolve o JSON gravado para a chave ou, se não houver linha, o padrão do catálogo.
func rawSetting(ctx context.Context, q rowQuerier, key string) (json.RawMessage, error) {
	var value string
	err := q.QueryRow(ctx, `SELECT value::text FROM instance_settings WHERE key = $1`, key).Scan(&value)
	if errors.Is(err, pgx.ErrNoRows) {
		def, known := catalogIndex[key]
		if !known {
			return nil, fmt.Errorf("%w: %s", ErrUnknownSetting, key)
		}
		return defaultJSON(def), nil
	}
	if err != nil {
		return nil, fmt.Errorf("leitura da configuração %s falhou: %w", key, err)
	}
	return json.RawMessage(value), nil
}

// Decimal lê uma chave decimal. O valor é gravado como string JSON; número JSON é aceito na leitura
// e convertido pela grafia, sem passar por ponto flutuante.
func (s *Settings) Decimal(ctx context.Context, key string) (decimal.Decimal, error) {
	raw, err := rawSetting(ctx, s.database.Pool(), key)
	if err != nil {
		return decimal.Decimal{}, err
	}
	return asDecimal(key, raw)
}

// Int lê uma chave inteira.
func (s *Settings) Int(ctx context.Context, key string) (int, error) {
	raw, err := rawSetting(ctx, s.database.Pool(), key)
	if err != nil {
		return 0, err
	}
	return asInt(key, raw)
}

// String lê uma chave de texto.
func (s *Settings) String(ctx context.Context, key string) (string, error) {
	raw, err := rawSetting(ctx, s.database.Pool(), key)
	if err != nil {
		return "", err
	}
	return asString(key, raw)
}

func asDecimal(key string, raw json.RawMessage) (decimal.Decimal, error) {
	text, _, err := scalar(raw)
	text = strings.TrimSpace(text)
	if err != nil || !integerOrDecimal.MatchString(text) {
		return decimal.Decimal{}, fmt.Errorf("%w: %s não é decimal", ErrSettingType, key)
	}
	value, err := decimal.NewFromString(text)
	if err != nil {
		return decimal.Decimal{}, fmt.Errorf("%w: %s não é decimal", ErrSettingType, key)
	}
	return value, nil
}

func asInt(key string, raw json.RawMessage) (int, error) {
	text, isString, err := scalar(raw)
	if err != nil || isString {
		return 0, fmt.Errorf("%w: %s não é inteiro", ErrSettingType, key)
	}
	value, err := strconv.Atoi(text)
	if err != nil {
		return 0, fmt.Errorf("%w: %s não é inteiro", ErrSettingType, key)
	}
	return value, nil
}

func asString(key string, raw json.RawMessage) (string, error) {
	text, isString, err := scalar(raw)
	if err != nil || !isString {
		return "", fmt.Errorf("%w: %s não é texto", ErrSettingType, key)
	}
	return text, nil
}

var integerOrDecimal = regexp.MustCompile(`^-?\d+(\.\d+)?$`)

// scalar decodifica um JSON escalar: devolve o texto e se era string. Número volta com a grafia original.
func scalar(raw json.RawMessage) (string, bool, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return "", false, err
	}
	switch v := value.(type) {
	case string:
		return v, true, nil
	case json.Number:
		return v.String(), false, nil
	default:
		return "", false, errors.New("valor não escalar")
	}
}

func defaultJSON(def SettingDef) json.RawMessage {
	if def.Type == SettingInteger {
		return json.RawMessage(def.Default)
	}
	encoded, _ := json.Marshal(def.Default)
	return encoded
}

// Setting é uma chave do catálogo com o valor vigente, como a API devolve.
type Setting struct {
	Key         string          `json:"key"`
	Value       json.RawMessage `json:"value"`
	Type        SettingType     `json:"type"`
	Label       string          `json:"label"`
	Description string          `json:"description"`
	Group       string          `json:"group"`
	ReadOnly    bool            `json:"read_only"`
	Default     json.RawMessage `json:"default"`
	Min         *string         `json:"min"`
	Max         *string         `json:"max"`
	IsDefault   bool            `json:"is_default"`
	UpdatedAt   *time.Time      `json:"updated_at"`
	UpdatedBy   *string         `json:"updated_by"`
	UpdatedByID *uuid.UUID      `json:"updated_by_id"`
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// list monta o catálogo com os valores gravados. Chave sem linha aparece com o padrão e is_default.
func list(ctx context.Context, q querier) ([]Setting, error) {
	type stored struct {
		value       string
		updatedAt   time.Time
		updatedByID *uuid.UUID
		updatedBy   *string
	}
	rows, err := q.Query(ctx,
		`SELECT s.key, s.value::text, s.updated_at, s.updated_by, u.full_name
		 FROM instance_settings s LEFT JOIN users u ON u.id = s.updated_by`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	current := map[string]stored{}
	for rows.Next() {
		var key string
		var row stored
		if err := rows.Scan(&key, &row.value, &row.updatedAt, &row.updatedByID, &row.updatedBy); err != nil {
			return nil, err
		}
		current[key] = row
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Setting, 0, len(catalog))
	for _, def := range catalog {
		item := Setting{
			Key: def.Key, Type: def.Type, Label: def.Label, Description: def.Description, Group: def.Group,
			ReadOnly: def.ReadOnly, Default: defaultJSON(def), Value: defaultJSON(def), IsDefault: true,
		}
		if def.Min != "" {
			value := def.Min
			item.Min = &value
		}
		if def.Max != "" {
			value := def.Max
			item.Max = &value
		}
		if row, ok := current[def.Key]; ok {
			at := row.updatedAt
			item.Value = json.RawMessage(row.value)
			item.IsDefault = false
			item.UpdatedAt = &at
			item.UpdatedBy = row.updatedBy
			item.UpdatedByID = row.updatedByID
		}
		out = append(out, item)
	}
	return out, nil
}

// List devolve todas as chaves do catálogo com o valor vigente.
func (s *Settings) List(ctx context.Context) ([]Setting, error) {
	return list(ctx, s.database.Pool())
}

var decimalInput = regexp.MustCompile(`^\d{1,14}(\.\d{1,6})?$`)

// normalize valida o valor recebido para a chave e devolve o JSON a gravar.
func normalize(def SettingDef, raw json.RawMessage) (json.RawMessage, string, string) {
	text, isString, err := scalar(raw)
	if err != nil {
		return nil, "invalid_type", def.Key + ": valor deve ser um texto ou um número"
	}
	switch def.Type {
	case SettingDecimal:
		if !isString {
			return nil, "invalid_type", def.Key + ": decimal deve ser enviado como string, por exemplo \"0.90\""
		}
		text = strings.TrimSpace(text)
		if !decimalInput.MatchString(text) {
			return nil, "invalid_value", def.Key + ": use ponto como separador e no máximo 6 casas decimais"
		}
		value, err := decimal.NewFromString(text)
		if err != nil {
			return nil, "invalid_value", def.Key + ": valor decimal inválido"
		}
		lower, _ := decimal.NewFromString(def.Min)
		upper, _ := decimal.NewFromString(def.Max)
		if value.LessThan(lower) || value.GreaterThan(upper) {
			return nil, "out_of_range", fmt.Sprintf("%s: deve ficar entre %s e %s", def.Key, def.Min, def.Max)
		}
		encoded, _ := json.Marshal(text)
		return encoded, "", ""
	case SettingInteger:
		if isString {
			return nil, "invalid_type", def.Key + ": deve ser um número inteiro, sem aspas"
		}
		value, err := strconv.Atoi(text)
		if err != nil {
			return nil, "invalid_value", def.Key + ": deve ser um número inteiro"
		}
		lower, _ := strconv.Atoi(def.Min)
		upper, _ := strconv.Atoi(def.Max)
		if value < lower || value > upper {
			return nil, "out_of_range", fmt.Sprintf("%s: deve ficar entre %s e %s", def.Key, def.Min, def.Max)
		}
		return json.RawMessage(strconv.Itoa(value)), "", ""
	default:
		if !isString {
			return nil, "invalid_type", def.Key + ": deve ser um texto"
		}
		text = strings.TrimSpace(text)
		lower, _ := strconv.Atoi(def.Min)
		upper, _ := strconv.Atoi(def.Max)
		if length := utf8.RuneCountInString(text); length < lower || length > upper {
			return nil, "out_of_range", fmt.Sprintf("%s: deve ter entre %s e %s caracteres", def.Key, def.Min, def.Max)
		}
		encoded, _ := json.Marshal(text)
		return encoded, "", ""
	}
}

// settingsLock serializa as alterações: a regra entre as duas confianças compara o valor recebido
// de uma com o valor gravado da outra, e duas alterações simultâneas poderiam passar cada uma
// contra um valor que a outra está trocando.
const settingsLock = `SELECT pg_advisory_xact_lock(hashtext('hermes.instance_settings'))`

// Update aplica todas as alterações ou nenhuma. Cada chave que de fato muda gera um registro em
// activity_logs com o valor anterior, o novo e o motivo. Valor igual ao vigente não grava nada.
func (s *Settings) Update(ctx context.Context, scope db.Scope, values map[string]json.RawMessage, reason string, entry Entry) ([]Setting, error) {
	reason = strings.TrimSpace(reason)
	failure := &SettingsError{}
	if reason == "" {
		failure.Fields = append(failure.Fields, httpx.FieldError{Field: "reason", Code: "required"})
		failure.Detail = "Informe o motivo da alteração"
	}
	if len(values) == 0 {
		failure.Fields = append(failure.Fields, httpx.FieldError{Field: "values", Code: "required"})
		if failure.Detail == "" {
			failure.Detail = "Informe ao menos uma configuração em values"
		}
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	normalized := make(map[string]json.RawMessage, len(values))
	for _, key := range keys {
		def, known := catalogIndex[key]
		code, detail := "", ""
		switch {
		case !known:
			code, detail = "unknown_key", key+": configuração desconhecida"
		case def.ReadOnly:
			code, detail = "read_only", key+": configuração somente leitura"
		default:
			normalized[key], code, detail = normalize(def, values[key])
		}
		if code != "" {
			failure.Fields = append(failure.Fields, httpx.FieldError{Field: key, Code: code})
			if failure.Detail == "" {
				failure.Detail = detail
			}
		}
	}
	if len(failure.Fields) > 0 {
		return nil, failure
	}

	var out []Setting
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, settingsLock); err != nil {
			return err
		}
		before, err := list(ctx, tx)
		if err != nil {
			return err
		}
		current := make(map[string]json.RawMessage, len(before))
		for _, item := range before {
			current[item.Key] = item.Value
		}

		effective := func(key string) (decimal.Decimal, error) {
			raw := current[key]
			if next, ok := normalized[key]; ok {
				raw = next
			}
			text, _, err := scalar(raw)
			if err != nil {
				return decimal.Decimal{}, err
			}
			return decimal.NewFromString(text)
		}
		_, touchesFloor := normalized[KeyReviewConfidenceFloor]
		_, touchesAuto := normalized[KeyAutoMatchConfidence]
		if touchesFloor || touchesAuto {
			floor, err := effective(KeyReviewConfidenceFloor)
			if err != nil {
				return fmt.Errorf("%w: %s", ErrSettingType, KeyReviewConfidenceFloor)
			}
			auto, err := effective(KeyAutoMatchConfidence)
			if err != nil {
				return fmt.Errorf("%w: %s", ErrSettingType, KeyAutoMatchConfidence)
			}
			if !floor.LessThan(auto) {
				inconsistent := &SettingsError{
					Detail: fmt.Sprintf("O piso de revisão (%s) deve ser menor que a confiança de conciliação automática (%s)",
						floor.String(), auto.String()),
				}
				for _, key := range []string{KeyReviewConfidenceFloor, KeyAutoMatchConfidence} {
					if _, sent := normalized[key]; sent {
						inconsistent.Fields = append(inconsistent.Fields, httpx.FieldError{Field: key, Code: "inconsistent"})
					}
				}
				return inconsistent
			}
		}

		for _, key := range keys {
			next := normalized[key]
			previous := current[key]
			if jsonEqual(previous, next) {
				continue
			}
			if _, err := tx.Exec(ctx,
				`INSERT INTO instance_settings (key, value, updated_by, updated_at)
				 VALUES ($1, $2::jsonb, $3, now())
				 ON CONFLICT (key) DO UPDATE
				 SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`,
				key, string(next), scope.UserID); err != nil {
				return err
			}
			log := entry
			log.ClientID = nil
			log.Action = "settings.updated"
			log.EntityType = "instance_setting"
			log.EntityID = key
			log.Before = map[string]any{"value": previous}
			log.After = map[string]any{"value": next, "reason": reason}
			if err := LogTx(ctx, tx, log); err != nil {
				return err
			}
		}
		out, err = list(ctx, tx)
		return err
	})
	return out, err
}

func jsonEqual(a, b json.RawMessage) bool {
	var compactA, compactB bytes.Buffer
	if json.Compact(&compactA, a) != nil || json.Compact(&compactB, b) != nil {
		return false
	}
	return bytes.Equal(compactA.Bytes(), compactB.Bytes())
}

func (h *Handler) RegisterSettings(r gin.IRouter) {
	settings := r.Group("/settings")
	settings.GET("", identity.RequirePermission("settings.read"), h.listSettings)
	settings.PATCH("", identity.RequirePermission("settings.write"), h.patchSettings)
}

func (h *Handler) listSettings(c *gin.Context) {
	if _, _, ok := principalOf(c); !ok {
		return
	}
	items, err := h.settings.List(c.Request.Context())
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: items})
}

func (h *Handler) patchSettings(c *gin.Context) {
	_, scope, ok := principalOf(c)
	if !ok {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10))
	if err != nil {
		httpx.BadRequest(c, "Corpo ilegível ou grande demais")
		return
	}
	var req struct {
		Values map[string]json.RawMessage `json:"values"`
		Reason string                     `json:"reason"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		httpx.BadRequest(c, "Corpo deve ser um JSON com values e reason")
		return
	}
	items, err := h.settings.Update(c.Request.Context(), scope, req.Values, req.Reason, RequestEntry(c))
	var invalid *SettingsError
	if errors.As(err, &invalid) {
		httpx.Unprocessable(c, invalid.Detail, invalid.Fields...)
		return
	}
	if err != nil {
		_ = c.Error(err)
		httpx.Internal(c)
		return
	}
	c.JSON(http.StatusOK, httpx.Collection{Data: items})
}

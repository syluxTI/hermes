package ops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

type settingRow struct {
	Key       string
	Value     string
	UpdatedBy *uuid.UUID
	UpdatedAt time.Time
}

func snapshotSettings(t *testing.T, admin *pgxpool.Pool) map[string]settingRow {
	t.Helper()
	rows, err := admin.Query(context.Background(), `SELECT key, value::text, updated_by, updated_at FROM instance_settings`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]settingRow{}
	for rows.Next() {
		var r settingRow
		if err := rows.Scan(&r.Key, &r.Value, &r.UpdatedBy, &r.UpdatedAt); err != nil {
			t.Fatal(err)
		}
		out[r.Key] = r
	}
	return out
}

// preserveSettings devolve o estado atual e garante que, ao fim do teste, instance_settings volte
// exatamente a ele: outros agentes leem essas chaves no mesmo banco.
func preserveSettings(t *testing.T, admin *pgxpool.Pool) map[string]settingRow {
	t.Helper()
	original := snapshotSettings(t, admin)
	t.Cleanup(func() {
		ctx := context.Background()
		err := pgx.BeginFunc(ctx, admin, func(tx pgx.Tx) error {
			for _, r := range original {
				if _, err := tx.Exec(ctx,
					`INSERT INTO instance_settings (key, value, updated_by, updated_at) VALUES ($1, $2::jsonb, $3, $4)
					 ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by,
					                                 updated_at = EXCLUDED.updated_at`,
					r.Key, r.Value, r.UpdatedBy, r.UpdatedAt); err != nil {
					return err
				}
			}
			keys := make([]string, 0, len(original))
			for key := range original {
				keys = append(keys, key)
			}
			_, err := tx.Exec(ctx, `DELETE FROM instance_settings WHERE NOT (key = ANY($1))`, keys)
			return err
		})
		if err != nil {
			t.Errorf("RESTAURAÇÃO DE instance_settings FALHOU: %v", err)
		}
	})
	return original
}

func assertSettingsUnchanged(t *testing.T, admin *pgxpool.Pool, original map[string]settingRow, context string) {
	t.Helper()
	current := snapshotSettings(t, admin)
	if len(current) != len(original) {
		t.Fatalf("%s: quantidade de chaves mudou de %d para %d", context, len(original), len(current))
	}
	for key, before := range original {
		after := current[key]
		if after.Value != before.Value || !after.UpdatedAt.Equal(before.UpdatedAt) {
			t.Fatalf("%s: %s mudou de %s para %s", context, key, before.Value, after.Value)
		}
	}
}

func TestCatalogCoversSeededKeysAndIsCoherent(t *testing.T) {
	e := setup(t)
	stored := snapshotSettings(t, e.admin)
	for key := range stored {
		if _, known := catalogIndex[key]; !known {
			t.Errorf("chave %s existe em instance_settings mas não está no catálogo", key)
		}
	}
	if len(catalogIndex) != len(catalog) {
		t.Fatal("catálogo com chave repetida")
	}
	for _, def := range catalog {
		if def.Label == "" || def.Description == "" || def.Group == "" {
			t.Errorf("%s: rótulo, descrição e grupo são obrigatórios", def.Key)
		}
		if def.ReadOnly {
			continue
		}
		// O padrão de cada chave tem de passar pela própria validação.
		if _, code, detail := normalize(def, defaultJSON(def)); code != "" {
			t.Errorf("padrão de %s não passa na validação: %s", def.Key, detail)
		}
	}
	floor, _ := decimal.NewFromString(catalogIndex[KeyReviewConfidenceFloor].Default)
	auto, _ := decimal.NewFromString(catalogIndex[KeyAutoMatchConfidence].Default)
	if !floor.LessThan(auto) {
		t.Error("padrões das confianças violam a regra de consistência")
	}
}

func TestSettingsTypedReader(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	stored := snapshotSettings(t, e.admin)

	auto, err := e.settings.Decimal(ctx, KeyAutoMatchConfidence)
	if err != nil {
		t.Fatalf("leitura decimal falhou: %v", err)
	}
	if want := strings.Trim(stored[KeyAutoMatchConfidence].Value, `"`); auto.String() != decimal.RequireFromString(want).String() {
		t.Errorf("decimal lido %s difere do gravado %s", auto, want)
	}
	rows, err := e.settings.Int(ctx, KeyIngestionPreviewRows)
	if err != nil || stored[KeyIngestionPreviewRows].Value != itoa(rows) {
		t.Errorf("inteiro lido %d difere do gravado %s (%v)", rows, stored[KeyIngestionPreviewRows].Value, err)
	}
	name, err := e.settings.String(ctx, KeyInstanceName)
	if err != nil || name == "" {
		t.Errorf("texto lido %q (%v)", name, err)
	}

	if _, err := e.settings.Int(ctx, KeyAutoMatchConfidence); !errors.Is(err, ErrSettingType) {
		t.Errorf("Int em chave decimal deveria dar ErrSettingType: %v", err)
	}
	if _, err := e.settings.Decimal(ctx, KeyInstanceName); !errors.Is(err, ErrSettingType) {
		t.Errorf("Decimal em chave de texto deveria dar ErrSettingType: %v", err)
	}
	if _, err := e.settings.String(ctx, KeyIngestionPreviewRows); !errors.Is(err, ErrSettingType) {
		t.Errorf("String em chave inteira deveria dar ErrSettingType: %v", err)
	}
	if _, err := e.settings.String(ctx, "nao.existe"); !errors.Is(err, ErrUnknownSetting) {
		t.Errorf("chave desconhecida deveria dar ErrUnknownSetting: %v", err)
	}
}

func itoa(n int) string {
	raw, _ := json.Marshal(n)
	return string(raw)
}

// A chave ausente é simulada numa transação administrativa que nunca é confirmada: as demais
// conexões continuam vendo a linha.
func TestSettingsReaderFallsBackToCatalogDefault(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	tx, err := e.admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM instance_settings WHERE key = ANY($1)`,
		[]string{KeyIngestionPreviewRows, KeyIngestionOCRMinConfidence, KeyInstanceName}); err != nil {
		t.Fatal(err)
	}

	raw, err := rawSetting(ctx, tx, KeyIngestionPreviewRows)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := asInt(KeyIngestionPreviewRows, raw); err != nil || n != 50 {
		t.Errorf("padrão inteiro deveria ser 50: %d (%v)", n, err)
	}
	raw, err = rawSetting(ctx, tx, KeyIngestionOCRMinConfidence)
	if err != nil {
		t.Fatal(err)
	}
	if d, err := asDecimal(KeyIngestionOCRMinConfidence, raw); err != nil || !d.Equal(decimal.RequireFromString("0.85")) {
		t.Errorf("padrão decimal deveria ser 0.85: %s (%v)", d, err)
	}
	raw, err = rawSetting(ctx, tx, KeyInstanceName)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := asString(KeyInstanceName, raw); err != nil || s != "LF Gestão Financeira" {
		t.Errorf("padrão de texto inesperado: %q (%v)", s, err)
	}

	items, err := list(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Key != KeyIngestionPreviewRows {
			continue
		}
		if !item.IsDefault || string(item.Value) != "50" || item.UpdatedAt != nil || item.UpdatedBy != nil {
			t.Errorf("chave ausente deveria aparecer com o padrão e is_default: %+v", item)
		}
	}
}

func TestSettingsUpdateRejectsInvalidInputWithoutChangingAnything(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	original := preserveSettings(t, e.admin)
	ctx := context.Background()
	entry := Entry{ActorUserID: &f.UserID}

	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	cases := []struct {
		name   string
		values map[string]json.RawMessage
		reason string
		field  string
		code   string
	}{
		{"motivo vazio", map[string]json.RawMessage{KeyInstanceName: raw(`"X"`)}, "   ", "reason", "required"},
		{"sem valores", map[string]json.RawMessage{}, "motivo", "values", "required"},
		{"chave desconhecida", map[string]json.RawMessage{"faturamento.meta": raw(`"1"`)}, "motivo", "faturamento.meta", "unknown_key"},
		{"somente leitura", map[string]json.RawMessage{KeyInstanceTenancy: raw(`"multi"`)}, "motivo", KeyInstanceTenancy, "read_only"},
		{"decimal como número", map[string]json.RawMessage{KeyAutoMatchConfidence: raw(`0.95`)}, "motivo", KeyAutoMatchConfidence, "invalid_type"},
		{"decimal com vírgula", map[string]json.RawMessage{KeyAutoMatchConfidence: raw(`"0,95"`)}, "motivo", KeyAutoMatchConfidence, "invalid_value"},
		{"decimal em notação científica", map[string]json.RawMessage{KeyAmountToleranceAbsolute: raw(`"1e-2"`)}, "motivo", KeyAmountToleranceAbsolute, "invalid_value"},
		{"decimal com 7 casas", map[string]json.RawMessage{KeyAmountToleranceRelative: raw(`"0.0000001"`)}, "motivo", KeyAmountToleranceRelative, "invalid_value"},
		{"confiança acima de 1", map[string]json.RawMessage{KeyIngestionOCRMinConfidence: raw(`"1.01"`)}, "motivo", KeyIngestionOCRMinConfidence, "out_of_range"},
		{"tolerância negativa", map[string]json.RawMessage{KeyAmountToleranceAbsolute: raw(`"-0.01"`)}, "motivo", KeyAmountToleranceAbsolute, "invalid_value"},
		{"tolerância relativa acima de 1", map[string]json.RawMessage{KeyAmountToleranceRelative: raw(`"1.5"`)}, "motivo", KeyAmountToleranceRelative, "out_of_range"},
		{"prévia abaixo de 10", map[string]json.RawMessage{KeyIngestionPreviewRows: raw(`9`)}, "motivo", KeyIngestionPreviewRows, "out_of_range"},
		{"prévia acima de 500", map[string]json.RawMessage{KeyIngestionPreviewRows: raw(`501`)}, "motivo", KeyIngestionPreviewRows, "out_of_range"},
		{"inteiro como string", map[string]json.RawMessage{KeyIngestionPreviewRows: raw(`"50"`)}, "motivo", KeyIngestionPreviewRows, "invalid_type"},
		{"inteiro fracionário", map[string]json.RawMessage{KeyDateWindowDays: raw(`3.5`)}, "motivo", KeyDateWindowDays, "invalid_value"},
		{"janela negativa", map[string]json.RawMessage{KeyDateWindowDays: raw(`-1`)}, "motivo", KeyDateWindowDays, "out_of_range"},
		{"validade zero", map[string]json.RawMessage{KeyReportsExpirationDays: raw(`0`)}, "motivo", KeyReportsExpirationDays, "out_of_range"},
		{"texto vazio", map[string]json.RawMessage{KeyInstanceName: raw(`"   "`)}, "motivo", KeyInstanceName, "out_of_range"},
		{"texto como número", map[string]json.RawMessage{KeyInstanceName: raw(`42`)}, "motivo", KeyInstanceName, "invalid_type"},
		{"valor nulo", map[string]json.RawMessage{KeyInstanceName: raw(`null`)}, "motivo", KeyInstanceName, "invalid_type"},
		{"valor objeto", map[string]json.RawMessage{KeyInstanceName: raw(`{"a":1}`)}, "motivo", KeyInstanceName, "invalid_type"},
		{"piso acima da confiança automática", map[string]json.RawMessage{KeyReviewConfidenceFloor: raw(`"0.99"`)}, "motivo", KeyReviewConfidenceFloor, "inconsistent"},
		{"confiança automática abaixo do piso", map[string]json.RawMessage{KeyAutoMatchConfidence: raw(`"0.10"`)}, "motivo", KeyAutoMatchConfidence, "inconsistent"},
		{"piso igual à confiança automática", map[string]json.RawMessage{KeyReviewConfidenceFloor: raw(`"0.80"`), KeyAutoMatchConfidence: raw(`"0.8"`)}, "motivo", KeyAutoMatchConfidence, "inconsistent"},
		// Atomicidade: uma chave válida junto de uma inválida não grava nenhuma das duas.
		{"válida junto de inválida", map[string]json.RawMessage{KeyInstanceName: raw(`"Nome que não pode ficar"`), KeyIngestionPreviewRows: raw(`9999`)}, "motivo", KeyIngestionPreviewRows, "out_of_range"},
		{"válida junto de inconsistente", map[string]json.RawMessage{KeyInstanceName: raw(`"Nome que não pode ficar"`), KeyReviewConfidenceFloor: raw(`"1"`)}, "motivo", KeyReviewConfidenceFloor, "inconsistent"},
	}
	for _, tc := range cases {
		_, err := e.settings.Update(ctx, f.Unrestricted(), tc.values, tc.reason, entry)
		var invalid *SettingsError
		if !errors.As(err, &invalid) {
			t.Errorf("%s: esperava SettingsError, veio %v", tc.name, err)
			assertSettingsUnchanged(t, e.admin, original, tc.name)
			continue
		}
		found := false
		for _, field := range invalid.Fields {
			found = found || (field.Field == tc.field && field.Code == tc.code)
		}
		if !found || invalid.Detail == "" {
			t.Errorf("%s: esperava %s/%s; veio %+v (%s)", tc.name, tc.field, tc.code, invalid.Fields, invalid.Detail)
		}
		assertSettingsUnchanged(t, e.admin, original, tc.name)
	}
	var logs int
	if err := e.admin.QueryRow(ctx, `SELECT count(*) FROM activity_logs WHERE actor_user_id = $1`, f.UserID).Scan(&logs); err != nil {
		t.Fatal(err)
	}
	if logs != 0 {
		t.Fatalf("alteração recusada gravou %d registros de trilha", logs)
	}
}

// Se a trilha não pode ser gravada, nenhuma chave muda: o ator inexistente viola a chave estrangeira
// de activity_logs depois de a primeira configuração já ter sido escrita na transação.
func TestSettingsUpdateRollsBackWhenAuditTrailFails(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	original := preserveSettings(t, e.admin)
	ghost := uuid.New()

	_, err := e.settings.Update(context.Background(), f.Unrestricted(), map[string]json.RawMessage{
		KeyInstanceName:          json.RawMessage(`"Nome que não pode ficar"`),
		KeySettlementWindowDays:  json.RawMessage(`11`),
		KeyReportsExpirationDays: json.RawMessage(`45`),
	}, "teste de atomicidade", Entry{ActorUserID: &ghost})
	if err == nil {
		t.Fatal("a alteração deveria falhar quando a trilha não pode ser gravada")
	}
	var invalid *SettingsError
	if errors.As(err, &invalid) {
		t.Fatalf("falha de gravação não é erro de validação: %v", err)
	}
	assertSettingsUnchanged(t, e.admin, original, "falha na trilha")
}

func TestSettingsUpdateAppliesAndAudits(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	original := preserveSettings(t, e.admin)
	ctx := context.Background()
	actor := userName(t, e.admin, f.UserID)

	var currentWindow int
	if err := json.Unmarshal([]byte(original[KeySettlementWindowDays].Value), &currentWindow); err != nil {
		t.Fatal(err)
	}
	newWindow := currentWindow + 1
	if newWindow > 90 {
		newWindow = currentWindow - 1
	}
	newName := "Instância de teste " + uuid.NewString()[:8]
	values := map[string]json.RawMessage{
		KeyInstanceName:         json.RawMessage(`"  ` + newName + `  "`),
		KeySettlementWindowDays: json.RawMessage(itoa(newWindow)),
		// Igual ao vigente: não é alteração, não grava nem audita.
		KeyIngestionPreviewRows: json.RawMessage(original[KeyIngestionPreviewRows].Value),
	}
	entry := Entry{ActorUserID: &f.UserID, IP: "198.51.100.4", RequestID: "req-settings"}
	items, err := e.settings.Update(ctx, f.Unrestricted(), values, "  ajuste solicitado pela diretoria  ", entry)
	if err != nil {
		t.Fatalf("alteração válida falhou: %v", err)
	}
	if len(items) != len(catalog) {
		t.Fatalf("a resposta deveria trazer o catálogo inteiro: %d", len(items))
	}
	byKey := map[string]Setting{}
	for _, item := range items {
		byKey[item.Key] = item
	}
	if got := byKey[KeyInstanceName]; string(got.Value) != `"`+newName+`"` || got.UpdatedBy == nil || *got.UpdatedBy != actor ||
		got.UpdatedByID == nil || *got.UpdatedByID != f.UserID || got.UpdatedAt == nil || got.IsDefault {
		t.Errorf("instance.name após alteração inesperado: %+v", got)
	}
	if got := byKey[KeySettlementWindowDays]; string(got.Value) != itoa(newWindow) {
		t.Errorf("janela de liquidação após alteração: %s", got.Value)
	}
	if got := byKey[KeyIngestionPreviewRows]; got.UpdatedAt == nil || !got.UpdatedAt.Equal(original[KeyIngestionPreviewRows].UpdatedAt) {
		t.Errorf("chave com valor igual ao vigente foi regravada: %+v", got)
	}
	// O leitor tipado enxerga o valor novo.
	if n, err := e.settings.Int(ctx, KeySettlementWindowDays); err != nil || n != newWindow {
		t.Errorf("leitor tipado não refletiu a alteração: %d (%v)", n, err)
	}
	if s, err := e.settings.String(ctx, KeyInstanceName); err != nil || s != newName {
		t.Errorf("leitor tipado não refletiu a alteração: %q (%v)", s, err)
	}

	logs, _, err := e.repo.ListLogs(ctx, f.Unrestricted(), LogFilter{ActorUserID: &f.UserID, ActionPrefix: "settings."}, 50, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 2 {
		t.Fatalf("esperava 2 registros de trilha (um por chave alterada); veio %d", len(logs))
	}
	for _, l := range logs {
		if l.Action != "settings.updated" || l.EntityType != "instance_setting" || l.EntityID == nil || l.ClientID != nil ||
			l.RequestID == nil || *l.RequestID != "req-settings" || l.IP == nil {
			t.Errorf("registro de trilha inesperado: %+v", l)
		}
		detail, err := e.repo.GetLog(ctx, f.Unrestricted(), l.ID)
		if err != nil {
			t.Fatal(err)
		}
		var before, after map[string]json.RawMessage
		if json.Unmarshal(detail.Before, &before) != nil || json.Unmarshal(detail.After, &after) != nil {
			t.Fatalf("before/after ilegíveis: %s %s", detail.Before, detail.After)
		}
		if !jsonEqual(before["value"], json.RawMessage(original[*l.EntityID].Value)) {
			t.Errorf("%s: before deveria ser %s, veio %s", *l.EntityID, original[*l.EntityID].Value, before["value"])
		}
		if !jsonEqual(after["value"], byKey[*l.EntityID].Value) || string(after["reason"]) != `"ajuste solicitado pela diretoria"` {
			t.Errorf("%s: after inesperado: %s", *l.EntityID, detail.After)
		}
	}
	// Escopo restrito não enxerga a trilha de configurações (não tem cliente).
	restricted, _, err := e.repo.ListLogs(ctx, f.Scope(), LogFilter{ActorUserID: &f.UserID, ActionPrefix: "settings."}, 50, nil)
	if err != nil || len(restricted) != 0 {
		t.Errorf("carteira restrita viu %d registros de configuração (%v)", len(restricted), err)
	}

	// Repetir o mesmo pedido não muda nem audita nada.
	if _, err := e.settings.Update(ctx, f.Unrestricted(), values, "de novo", entry); err != nil {
		t.Fatalf("repetição falhou: %v", err)
	}
	logs, _, _ = e.repo.ListLogs(ctx, f.Unrestricted(), LogFilter{ActorUserID: &f.UserID, ActionPrefix: "settings."}, 50, nil)
	if len(logs) != 2 {
		t.Errorf("repetição idêntica gravou trilha: %d registros", len(logs))
	}

	// As duas confianças podem mudar juntas para um par coerente que, uma a uma, seria recusado.
	// O par escolhido fica acima da confiança automática vigente, de modo que mudar só o piso falharia.
	_, err = e.settings.Update(ctx, f.Unrestricted(), map[string]json.RawMessage{
		KeyReviewConfidenceFloor: json.RawMessage(`"0.97"`),
		KeyAutoMatchConfidence:   json.RawMessage(`"0.99"`),
	}, "par coerente", entry)
	if err != nil {
		t.Fatalf("par coerente de confianças foi recusado: %v", err)
	}
	floor, _ := e.settings.Decimal(ctx, KeyReviewConfidenceFloor)
	auto, _ := e.settings.Decimal(ctx, KeyAutoMatchConfidence)
	if !floor.Equal(decimal.RequireFromString("0.97")) || !auto.Equal(decimal.RequireFromString("0.99")) {
		t.Errorf("confianças após alteração: %s / %s", floor, auto)
	}
	// Decimal permanece string JSON no banco.
	var kind string
	if err := e.admin.QueryRow(ctx, `SELECT jsonb_typeof(value) FROM instance_settings WHERE key = $1`, KeyAutoMatchConfidence).Scan(&kind); err != nil || kind != "string" {
		t.Errorf("decimal gravado como %s (%v)", kind, err)
	}
}

func TestSettingsHTTP(t *testing.T) {
	e := setup(t)
	f := dbtest.NewFixture(t, e.admin)
	original := preserveSettings(t, e.admin)

	nobody := router(e.handler, principalFor(e, t, f, true))
	reader := router(e.handler, principalFor(e, t, f, true, "settings.read"))
	writer := router(e.handler, principalFor(e, t, f, true, "settings.read", "settings.write"))

	if status, _ := call(t, nobody, http.MethodGet, "/settings", nil); status != http.StatusForbidden {
		t.Fatalf("GET sem settings.read deveria dar 403; deu %d", status)
	}
	patch := map[string]any{"values": map[string]any{KeyInstanceName: "Não pode"}, "reason": "teste"}
	if status, _ := call(t, reader, http.MethodPatch, "/settings", patch); status != http.StatusForbidden {
		t.Fatalf("PATCH sem settings.write deveria dar 403; deu %d", status)
	}
	assertSettingsUnchanged(t, e.admin, original, "PATCH sem permissão")

	status, body := call(t, reader, http.MethodGet, "/settings", nil)
	if status != http.StatusOK {
		t.Fatalf("GET deu %d: %s", status, body)
	}
	list := decode[struct {
		Data []map[string]any `json:"data"`
	}](t, body)
	if len(list.Data) != len(catalog) {
		t.Fatalf("GET deveria devolver as %d chaves do catálogo; devolveu %d", len(catalog), len(list.Data))
	}
	for _, item := range list.Data {
		key := item["key"].(string)
		for _, field := range []string{"value", "type", "label", "description", "group", "updated_at", "updated_by", "read_only"} {
			if _, present := item[field]; !present {
				t.Errorf("%s: campo %s ausente", key, field)
			}
		}
		switch item["type"] {
		case "decimal":
			// Decimal nunca trafega como número JSON.
			if _, isString := item["value"].(string); !isString {
				t.Errorf("%s: decimal deveria vir como string JSON: %v", key, item["value"])
			}
		case "integer":
			if _, isNumber := item["value"].(float64); !isNumber {
				t.Errorf("%s: inteiro deveria vir como número JSON: %v", key, item["value"])
			}
		}
		if key == KeyInstanceTenancy && item["read_only"] != true {
			t.Errorf("instance.tenancy deveria ser somente leitura")
		}
	}

	for name, payload := range map[string]any{
		"sem motivo":         map[string]any{"values": map[string]any{KeyInstanceName: "X"}},
		"chave desconhecida": map[string]any{"values": map[string]any{"x.y": 1}, "reason": "r"},
		"decimal numérico":   `{"values":{"reconciliation.auto_match_confidence":0.95},"reason":"r"}`,
		"somente leitura":    map[string]any{"values": map[string]any{KeyInstanceTenancy: "multi"}, "reason": "r"},
	} {
		status, body := call(t, writer, http.MethodPatch, "/settings", payload)
		problem := decode[struct {
			Errors []struct{ Field, Code string } `json:"errors"`
			Detail string                         `json:"detail"`
		}](t, body)
		if status != http.StatusUnprocessableEntity || len(problem.Errors) == 0 || problem.Detail == "" {
			t.Errorf("%s: esperava 422 com errors; veio %d %s", name, status, body)
		}
	}
	if status, _ := call(t, writer, http.MethodPatch, "/settings", `{"values": [`); status != http.StatusBadRequest {
		t.Errorf("JSON malformado deveria dar 400; deu %d", status)
	}
	assertSettingsUnchanged(t, e.admin, original, "PATCH inválido")

	var days int
	if err := json.Unmarshal([]byte(original[KeyDateWindowDays].Value), &days); err != nil {
		t.Fatal(err)
	}
	next := days + 1
	if next > 60 {
		next = days - 1
	}
	status, body = call(t, writer, http.MethodPatch, "/settings",
		map[string]any{"values": map[string]any{KeyDateWindowDays: next}, "reason": "ajuste de janela"})
	if status != http.StatusOK {
		t.Fatalf("PATCH válido deu %d: %s", status, body)
	}
	updated := decode[struct {
		Data []Setting `json:"data"`
	}](t, body)
	found := false
	for _, item := range updated.Data {
		if item.Key == KeyDateWindowDays {
			found = string(item.Value) == itoa(next) && item.UpdatedBy != nil && *item.UpdatedBy == userName(t, e.admin, f.UserID)
		}
	}
	if !found {
		t.Fatalf("PATCH não refletiu a alteração com o autor: %s", body)
	}
	var agent *string
	if err := e.admin.QueryRow(context.Background(),
		`SELECT user_agent FROM activity_logs WHERE actor_user_id = $1 AND action = 'settings.updated' AND entity_id = $2`,
		f.UserID, KeyDateWindowDays).Scan(&agent); err != nil || agent == nil || *agent != "hermes-teste" {
		t.Errorf("trilha do PATCH via HTTP ausente ou sem metadados: %v", err)
	}
}

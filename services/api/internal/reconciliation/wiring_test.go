package reconciliation

import (
	"testing"

	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
	"github.com/sylux/hermes/services/api/internal/reconciliation/engine"
)

// As dependências reais do main.go satisfazem as interfaces do serviço.
var (
	_ Settings = (*ops.Settings)(nil)
	_ Queue    = (*jobs.Queue)(nil)
)

// Com as configurações reais da instância (instance_settings, incluindo a chave semeada em 0018), o
// ruleset congelado é válido para o motor.
func TestRulesetFromInstanceSettings(t *testing.T) {
	app := dbtest.App(t)
	service := NewService(NewRepository(app), ops.NewSettings(app), &fakeQueue{})
	ruleset, err := service.currentRuleset(ctxT(t))
	if err != nil {
		t.Fatalf("leitura das configurações de conciliação falhou: %v", err)
	}
	if _, err := engine.NewScorer(ruleset); err != nil {
		t.Fatalf("o ruleset montado das configurações da instância é inválido: %v", err)
	}
	if ruleset.Version != engine.RulesetVersion || len(ruleset.Weights) != 13 || ruleset.MaterialDifference.IsNegative() ||
		ruleset.Timezone != "America/Sao_Paulo" {
		t.Errorf("ruleset: %+v", ruleset)
	}
}

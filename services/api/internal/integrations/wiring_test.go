package integrations

import (
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
)

// As linhas de ligação em cmd/api e cmd/worker passam estes tipos concretos ao serviço.
var (
	_ Queue        = (*jobs.Queue)(nil)
	_ Settings     = (*ops.Settings)(nil)
	_ JobRegistrar = (*jobs.Runner)(nil)
)

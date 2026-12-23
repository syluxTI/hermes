package metrics

import (
	"context"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/housekeeping"
)

type atomicGauge struct{ v atomic.Int64 }

func (g *atomicGauge) add(delta int64) { g.v.Add(delta) }

func (r *Registry) inFlightGauge() *atomicGauge {
	g := &atomicGauge{}
	r.Register("http", func(context.Context) ([]Sample, error) {
		return []Sample{{
			Name:  "hermes_http_requests_in_flight",
			Help:  "Requisições HTTP em atendimento neste instante.",
			Value: float64(g.v.Load()),
		}}, nil
	})
	return g
}

// RegisterProcess registra identificação do build e sinais básicos do processo.
// service é "hermes-api" ou "hermes-worker"; build é a versão embutida na compilação.
func RegisterProcess(reg *Registry, service, build string) {
	started := time.Now()
	reg.Register("process", func(context.Context) ([]Sample, error) {
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		return []Sample{
			{Name: "hermes_build_info", Help: "Sempre 1; os rótulos identificam serviço, build e versão do Go.",
				Labels: []Label{{"service", service}, {"build", build}, {"go_version", runtime.Version()}}, Value: 1},
			{Name: "hermes_process_start_time_seconds", Help: "Instante de início do processo (epoch Unix).",
				Value: float64(started.Unix())},
			{Name: "hermes_go_goroutines", Help: "Goroutines ativas.", Value: float64(runtime.NumGoroutine())},
			{Name: "hermes_go_heap_alloc_bytes", Help: "Bytes de heap em uso.", Value: float64(mem.HeapAlloc)},
		}, nil
	})
}

// RegisterPool registra o estado do pool de conexões com o PostgreSQL.
func RegisterPool(reg *Registry, pool *pgxpool.Pool) {
	reg.Register("db_pool", func(context.Context) ([]Sample, error) {
		s := pool.Stat()
		const conns = "hermes_db_pool_connections"
		const connsHelp = "Conexões do pool por estado (acquired, idle, constructing)."
		return []Sample{
			{Name: conns, Help: connsHelp, Labels: []Label{{"state", "acquired"}}, Value: float64(s.AcquiredConns())},
			{Name: conns, Help: connsHelp, Labels: []Label{{"state", "idle"}}, Value: float64(s.IdleConns())},
			{Name: conns, Help: connsHelp, Labels: []Label{{"state", "constructing"}}, Value: float64(s.ConstructingConns())},
			{Name: "hermes_db_pool_max_connections", Help: "Teto de conexões do pool.", Value: float64(s.MaxConns())},
			{Name: "hermes_db_pool_acquire_total", Help: "Aquisições de conexão concluídas.", Type: "counter", Value: float64(s.AcquireCount())},
			{Name: "hermes_db_pool_acquire_wait_total", Help: "Aquisições que precisaram esperar por conexão livre (pool esgotado).", Type: "counter", Value: float64(s.EmptyAcquireCount())},
			{Name: "hermes_db_pool_acquire_canceled_total", Help: "Aquisições canceladas antes de obter conexão.", Type: "counter", Value: float64(s.CanceledAcquireCount())},
			{Name: "hermes_db_pool_acquire_duration_seconds_total", Help: "Tempo acumulado esperando conexão, em segundos.", Type: "counter", Value: s.AcquireDuration().Seconds()},
		}, nil
	})
}

// TaskStatuses são os estados de tarefa do esquema (tasks_status_check).
var TaskStatuses = []string{"queued", "running", "succeeded", "failed", "dead_letter"}

// RegisterTasks registra o estado das filas: tarefas por fila e estado, idade da tarefa vencida
// mais antiga e travas expiradas. Só tarefas de máquina entram (as atribuídas a pessoas não são fila).
//
// A consulta roda em escopo irrestrito e agrega por fila: nenhum identificador de cliente sai daqui.
// queues lista as filas conhecidas, para que apareçam com zero quando vazias; filas presentes no
// banco e ausentes da lista também são reportadas. O resultado é reaproveitado por cacheTTL.
func RegisterTasks(reg *Registry, database *db.DB, queues []string, cacheTTL time.Duration) {
	collect := func(ctx context.Context) ([]Sample, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		type key struct{ queue, status string }
		counts := map[key]float64{}
		oldest := map[string]float64{}
		expired := map[string]float64{}
		for _, q := range queues {
			for _, st := range TaskStatuses {
				counts[key{q, st}] = 0
			}
			oldest[q] = 0
			expired[q] = 0
		}

		err := database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `
				SELECT queue, status, count(*)::float8,
				       COALESCE(EXTRACT(EPOCH FROM now() - min(scheduled_for)
				                FILTER (WHERE status = 'queued' AND scheduled_for <= now())), 0)::float8,
				       (count(*) FILTER (WHERE status = 'running' AND scheduled_for <= now()))::float8
				  FROM tasks
				 WHERE assigned_to_user_id IS NULL
				 GROUP BY queue, status`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var queue, status string
				var n, age, exp float64
				if err := rows.Scan(&queue, &status, &n, &age, &exp); err != nil {
					return err
				}
				counts[key{queue, status}] = n
				if _, seen := oldest[queue]; !seen {
					oldest[queue], expired[queue] = 0, 0
				}
				if status == "queued" {
					oldest[queue] = age
				}
				if status == "running" {
					expired[queue] = exp
				}
			}
			return rows.Err()
		})
		if err != nil {
			return nil, err
		}

		samples := make([]Sample, 0, len(counts)+2*len(oldest))
		for k, n := range counts {
			samples = append(samples, Sample{
				Name:   "hermes_tasks",
				Help:   "Tarefas de máquina por fila e estado (queued, running, succeeded, failed, dead_letter).",
				Labels: []Label{{"queue", k.queue}, {"status", k.status}}, Value: n,
			})
		}
		for q, age := range oldest {
			samples = append(samples, Sample{
				Name:   "hermes_tasks_oldest_queued_age_seconds",
				Help:   "Há quantos segundos a tarefa enfileirada e já vencida mais antiga espera; 0 se não há nenhuma.",
				Labels: []Label{{"queue", q}}, Value: age,
			})
		}
		for q, n := range expired {
			samples = append(samples, Sample{
				Name:   "hermes_tasks_running_expired",
				Help:   "Tarefas em execução com a trava vencida (worker interrompido ou parado).",
				Labels: []Label{{"queue", q}}, Value: n,
			})
		}
		return samples, nil
	}
	reg.Register("tasks", Cached(cacheTTL, collect))
}

// RegisterSchema registra a versão de esquema aplicada no banco e a esperada pelo binário.
func RegisterSchema(reg *Registry, database *db.DB, expected string) {
	collect := func(ctx context.Context) ([]Sample, error) {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		applied, err := database.SchemaVersion(ctx)
		if err != nil {
			return nil, err
		}
		match := 0.0
		if expected == "" || applied == expected {
			match = 1
		}
		return []Sample{
			{Name: "hermes_schema_info", Help: "Sempre 1; os rótulos trazem a migração aplicada e a esperada pelo binário.",
				Labels: []Label{{"applied", applied}, {"expected", expected}}, Value: 1},
			{Name: "hermes_schema_up_to_date", Help: "1 se a migração aplicada é a esperada pelo binário; 0 se diverge.", Value: match},
		}, nil
	}
	reg.Register("schema", Cached(30*time.Second, collect))
}

// Resultados de tarefa reportados pelo runner (jobs.RunnerOptions.Observer).
const (
	OutcomeSuccess    = "sucesso"
	OutcomeRetry      = "nova_tentativa"
	OutcomeDeadLetter = "dead_letter"
)

// JobObserver devolve a função a ligar em jobs.RunnerOptions.Observer. Conta as execuções por fila,
// tipo e resultado, mede a duração e mantém um contador só de falhas (nova_tentativa e dead_letter).
func JobObserver(reg *Registry) func(queue, taskType, outcome string, duration time.Duration) {
	total := reg.Counter("hermes_jobs_total",
		"Execuções de tarefa por fila, tipo e resultado (sucesso, nova_tentativa, dead_letter, devolvida, trava_perdida).",
		"queue", "type", "outcome")
	failures := reg.Counter("hermes_job_failures_total",
		"Execuções de tarefa que falharam (nova tentativa agendada ou dead_letter), por fila e tipo.", "queue", "type")
	duration := reg.Histogram("hermes_job_duration_seconds",
		"Duração das execuções de tarefa em segundos, por fila e tipo.", JobBuckets, "queue", "type")
	return func(queue, taskType, outcome string, d time.Duration) {
		total.Inc(queue, taskType, outcome)
		if outcome == OutcomeRetry || outcome == OutcomeDeadLetter {
			failures.Inc(queue, taskType)
		}
		duration.Observe(d.Seconds(), queue, taskType)
	}
}

// InstrumentRoutines embrulha as rotinas periódicas para contar execuções e falhas e registrar o
// instante do último sucesso (uma rotina que parou de rodar aparece pela idade desse instante).
func InstrumentRoutines(reg *Registry, routines ...housekeeping.Routine) []housekeeping.Routine {
	runs := reg.Counter("hermes_housekeeping_runs_total",
		"Execuções das rotinas periódicas por rotina e resultado (sucesso, falha).", "routine", "result")
	changed := reg.Counter("hermes_housekeeping_changed_total",
		"Registros alterados pelas rotinas periódicas, por rotina.", "routine")
	lastSuccess := make([]atomic.Int64, len(routines))

	out := make([]housekeeping.Routine, len(routines))
	for i, routine := range routines {
		run := routine.Run
		name := routine.Name
		slot := &lastSuccess[i]
		out[i] = housekeeping.Routine{Name: name, Interval: routine.Interval, Run: func(ctx context.Context) (int, error) {
			n, err := run(ctx)
			switch {
			case err == nil:
				runs.Inc(name, "sucesso")
				changed.Add(float64(n), name)
				slot.Store(time.Now().Unix())
			case ctx.Err() == nil:
				// Erro por encerramento do processo não é falha da rotina.
				runs.Inc(name, "falha")
			}
			return n, err
		}}
	}
	reg.Register("housekeeping", func(context.Context) ([]Sample, error) {
		samples := make([]Sample, 0, 2*len(routines))
		for i, routine := range routines {
			samples = append(samples, Sample{
				Name:   "hermes_housekeeping_interval_seconds",
				Help:   "Intervalo configurado de cada rotina periódica, em segundos (base do alerta de rotina parada).",
				Labels: []Label{{"routine", routine.Name}}, Value: routine.Interval.Seconds(),
			})
			if at := lastSuccess[i].Load(); at > 0 {
				samples = append(samples, Sample{
					Name:   "hermes_housekeeping_last_success_timestamp_seconds",
					Help:   "Instante (epoch Unix) do último sucesso de cada rotina periódica; ausente se nunca concluiu.",
					Labels: []Label{{"routine", routine.Name}}, Value: float64(at),
				})
			}
		}
		return samples, nil
	})
	return out
}

// Package housekeeping executa as rotinas periódicas do worker (expiração de relatórios,
// reconciliação de entidades presas), tanto no binário do worker quanto no worker embutido da API.
package housekeeping

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Routine é uma rotina periódica. Run devolve quantos registros alterou.
type Routine struct {
	Name     string
	Interval time.Duration
	Run      func(ctx context.Context) (int, error)
}

// Run executa cada rotina imediatamente e depois a cada intervalo, até o contexto encerrar.
// Só retorna quando todas as rotinas pararam. Falha de uma execução é registrada e não interrompe as demais.
func Run(ctx context.Context, logger *slog.Logger, routines ...Routine) {
	var wg sync.WaitGroup
	for _, routine := range routines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ticker := time.NewTicker(routine.Interval)
			defer ticker.Stop()
			for {
				if ctx.Err() != nil {
					return
				}
				changed, err := routine.Run(ctx)
				switch {
				case err != nil && ctx.Err() == nil:
					logger.Error("rotina periódica falhou", slog.String("rotina", routine.Name), slog.String("erro", err.Error()))
				case err == nil && changed > 0:
					logger.Info("rotina periódica concluída", slog.String("rotina", routine.Name), slog.Int("quantidade", changed))
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	}
	wg.Wait()
}

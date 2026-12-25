package storagecopy

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sylux/hermes/services/api/internal/platform/storage"
)

type Source interface {
	storage.Backend
	storage.Lister
}

type Options struct {
	Workers   int
	DryRun    bool
	Verify    bool
	StopAfter int
	Progress  func(format string, args ...any)
}

type Failure struct {
	Key    string
	Reason string
}

type Result struct {
	Listed    int
	Copied    int
	Skipped   int
	Failed    int
	BytesRead int64
	Failures  []Failure
	Elapsed   time.Duration
	DryRun    bool
}

func (r Result) Complete() bool { return r.Failed == 0 }

func Run(ctx context.Context, origem Source, destino storage.Backend, opts Options) (Result, error) {
	if origem == nil || destino == nil {
		return Result{}, errors.New("origem e destino são obrigatórios")
	}
	if origem.Root() == destino.Root() {
		return Result{}, fmt.Errorf("origem e destino são o mesmo acervo (%s): nada a copiar", origem.Root())
	}
	if opts.Workers < 1 {
		opts.Workers = 4
	}
	if opts.Workers > 64 {
		return Result{}, errors.New("o número de trabalhadores deve estar entre 1 e 64")
	}
	report := func(format string, args ...any) {
		if opts.Progress != nil {
			opts.Progress(format, args...)
		}
	}

	inicio := time.Now()
	var listados, copiados, pulados, falhos int64
	var bytesLidos int64
	var mu sync.Mutex
	falhas := []Failure{}

	registrarFalha := func(chave, motivo string) {
		atomic.AddInt64(&falhos, 1)
		mu.Lock()
		if len(falhas) < 100 {
			falhas = append(falhas, Failure{Key: chave, Reason: motivo})
		}
		mu.Unlock()
	}

	fila := make(chan string)
	var wg sync.WaitGroup
	ctxTrabalho, cancelar := context.WithCancel(ctx)
	defer cancelar()

	for range opts.Workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for chave := range fila {
				if ctxTrabalho.Err() != nil {
					return
				}
				estado, err := copiarUm(ctxTrabalho, origem, destino, chave, opts)
				switch {
				case err != nil:
					registrarFalha(chave, err.Error())
				case estado == puladoExistente:
					atomic.AddInt64(&pulados, 1)
				default:
					atomic.AddInt64(&copiados, 1)
					atomic.AddInt64(&bytesLidos, estado.bytes())
				}
			}
		}()
	}

	erroListagem := origem.Keys(ctx, func(chave string, _ int64) error {
		total := atomic.AddInt64(&listados, 1)
		if opts.StopAfter > 0 && total > int64(opts.StopAfter) {
			atomic.AddInt64(&listados, -1)
			return storage.ErrStopWalk
		}
		if total%500 == 0 {
			report("  %d objeto(s) enumerado(s)", total)
		}
		select {
		case fila <- chave:
			return nil
		case <-ctxTrabalho.Done():
			return ctxTrabalho.Err()
		}
	})
	close(fila)
	wg.Wait()

	resultado := Result{
		Listed:    int(atomic.LoadInt64(&listados)),
		Copied:    int(atomic.LoadInt64(&copiados)),
		Skipped:   int(atomic.LoadInt64(&pulados)),
		Failed:    int(atomic.LoadInt64(&falhos)),
		BytesRead: atomic.LoadInt64(&bytesLidos),
		Failures:  falhas,
		Elapsed:   time.Since(inicio),
		DryRun:    opts.DryRun,
	}
	sort.Slice(resultado.Failures, func(i, j int) bool {
		return resultado.Failures[i].Key < resultado.Failures[j].Key
	})
	if erroListagem != nil {
		return resultado, fmt.Errorf("enumeração da origem falhou: %w", erroListagem)
	}
	return resultado, nil
}

type estadoCopia int64

const (
	puladoExistente estadoCopia = -1
)

func (e estadoCopia) bytes() int64 {
	if e < 0 {
		return 0
	}
	return int64(e)
}

func copiarUm(ctx context.Context, origem storage.Backend, destino storage.Backend, chave string,
	opts Options) (estadoCopia, error) {
	tamanhoOrigem, err := origem.Stat(ctx, chave)
	if err != nil {
		return 0, fmt.Errorf("leitura do tamanho na origem: %w", err)
	}

	tamanhoDestino, err := destino.Stat(ctx, chave)
	switch {
	case err == nil && tamanhoDestino == tamanhoOrigem:
		if opts.Verify {
			if err := destino.Verify(ctx, chave); err != nil {
				return 0, fmt.Errorf("objeto já presente no destino não confere: %w", err)
			}
		}
		return puladoExistente, nil
	case err == nil && tamanhoDestino != tamanhoOrigem:
		return 0, fmt.Errorf("%w: destino já tem %d bytes e a origem tem %d",
			storage.ErrCorrupted, tamanhoDestino, tamanhoOrigem)
	case !errors.Is(err, storage.ErrNotFound):
		return 0, fmt.Errorf("leitura do tamanho no destino: %w", err)
	}

	if err := origem.Verify(ctx, chave); err != nil {
		return 0, fmt.Errorf("origem não confere com o próprio endereço: %w", err)
	}
	if opts.DryRun {
		return estadoCopia(tamanhoOrigem), nil
	}

	leitor, err := origem.Open(ctx, chave)
	if err != nil {
		return 0, fmt.Errorf("abertura na origem: %w", err)
	}
	defer func() { _ = leitor.Close() }()

	gravada, _, tamanhoGravado, err := destino.Put(ctx, leitor)
	if err != nil {
		return 0, fmt.Errorf("gravação no destino: %w", err)
	}
	if gravada != chave {
		return 0, fmt.Errorf("o destino devolveu a chave %s para o conteúdo de %s", gravada, chave)
	}
	if tamanhoGravado != tamanhoOrigem {
		return 0, fmt.Errorf("%w: gravados %d bytes para um objeto de %d",
			storage.ErrCorrupted, tamanhoGravado, tamanhoOrigem)
	}
	if err := destino.Verify(ctx, chave); err != nil {
		return 0, fmt.Errorf("conferência no destino após a cópia: %w", err)
	}
	return estadoCopia(tamanhoOrigem), nil
}

func Compare(ctx context.Context, origem Source, destino Source) (faltando []string, divergentes []string, err error) {
	noDestino := map[string]int64{}
	if err := destino.Keys(ctx, func(chave string, tamanho int64) error {
		noDestino[chave] = tamanho
		return nil
	}); err != nil {
		return nil, nil, fmt.Errorf("enumeração do destino falhou: %w", err)
	}
	err = origem.Keys(ctx, func(chave string, tamanho int64) error {
		tamanhoDestino, presente := noDestino[chave]
		switch {
		case !presente:
			faltando = append(faltando, chave)
		case tamanhoDestino != tamanho:
			divergentes = append(divergentes, chave)
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("enumeração da origem falhou: %w", err)
	}
	sort.Strings(faltando)
	sort.Strings(divergentes)
	return faltando, divergentes, nil
}

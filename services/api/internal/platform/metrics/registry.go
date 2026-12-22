// Package metrics expõe métricas operacionais no formato de texto do Prometheus (versão 0.0.4)
// usando só a biblioteca padrão.
//
// Regra de projeto: nenhuma métrica carrega dado de cliente nem rótulo por cliente. Os rótulos são
// todos de cardinalidade limitada e conhecida em tempo de compilação (rota registrada, método,
// status, fila, tipo de tarefa, rotina). Valores financeiros nunca entram aqui.
package metrics

import (
	"context"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Label é um par nome/valor de rótulo.
type Label struct {
	Name, Value string
}

// Sample é uma medida instantânea produzida por um coletor.
type Sample struct {
	Name   string
	Help   string
	Type   string // "gauge" ou "counter"
	Labels []Label
	Value  float64
}

// Collector produz medidas no momento da coleta (estado do pool, da fila, do processo).
type Collector func(ctx context.Context) ([]Sample, error)

// DefaultBuckets são os limites, em segundos, do histograma de latência HTTP.
var DefaultBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}

// JobBuckets são os limites, em segundos, do histograma de duração de tarefas.
var JobBuckets = []float64{0.05, 0.25, 1, 5, 15, 60, 300, 900}

const keySeparator = "\xff"

// Registry guarda contadores e histogramas do processo e os coletores registrados.
// É seguro para uso concorrente.
type Registry struct {
	mu         sync.Mutex
	counters   map[string]*CounterVec
	histograms map[string]*HistogramVec
	collectors []namedCollector
}

type namedCollector struct {
	name    string
	collect Collector
}

// NewRegistry cria um registro vazio.
func NewRegistry() *Registry {
	return &Registry{
		counters:   make(map[string]*CounterVec),
		histograms: make(map[string]*HistogramVec),
	}
}

// CounterVec é um contador monotônico com rótulos.
type CounterVec struct {
	name, help string
	labels     []string
	mu         sync.Mutex
	values     map[string]float64
}

// Counter devolve (criando se preciso) o contador de nome dado. Pedir o mesmo nome com rótulos
// diferentes é erro de programação e causa pânico na inicialização.
func (r *Registry) Counter(name, help string, labels ...string) *CounterVec {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.counters[name]; ok {
		if !sameLabels(c.labels, labels) {
			panic("metrics: contador " + name + " registrado com rótulos diferentes")
		}
		return c
	}
	c := &CounterVec{name: name, help: help, labels: labels, values: make(map[string]float64)}
	r.counters[name] = c
	return c
}

// Add soma delta (não negativo) à série identificada pelos valores de rótulo, na ordem do registro.
func (c *CounterVec) Add(delta float64, labelValues ...string) {
	if delta < 0 || len(labelValues) != len(c.labels) {
		return
	}
	key := strings.Join(labelValues, keySeparator)
	c.mu.Lock()
	c.values[key] += delta
	c.mu.Unlock()
}

// Inc soma 1.
func (c *CounterVec) Inc(labelValues ...string) { c.Add(1, labelValues...) }

// HistogramVec é um histograma cumulativo com rótulos.
type HistogramVec struct {
	name, help string
	labels     []string
	buckets    []float64
	mu         sync.Mutex
	series     map[string]*histogram
}

type histogram struct {
	counts []uint64 // um por limite; não cumulativo
	sum    float64
	count  uint64
}

// Histogram devolve (criando se preciso) o histograma de nome dado.
func (r *Registry) Histogram(name, help string, buckets []float64, labels ...string) *HistogramVec {
	r.mu.Lock()
	defer r.mu.Unlock()
	if h, ok := r.histograms[name]; ok {
		if !sameLabels(h.labels, labels) {
			panic("metrics: histograma " + name + " registrado com rótulos diferentes")
		}
		return h
	}
	sorted := append([]float64(nil), buckets...)
	sort.Float64s(sorted)
	h := &HistogramVec{name: name, help: help, labels: labels, buckets: sorted, series: make(map[string]*histogram)}
	r.histograms[name] = h
	return h
}

// Observe registra uma observação.
func (h *HistogramVec) Observe(value float64, labelValues ...string) {
	if len(labelValues) != len(h.labels) || math.IsNaN(value) {
		return
	}
	key := strings.Join(labelValues, keySeparator)
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.series[key]
	if !ok {
		s = &histogram{counts: make([]uint64, len(h.buckets))}
		h.series[key] = s
	}
	for i, limit := range h.buckets {
		if value <= limit {
			s.counts[i]++
			break
		}
	}
	s.sum += value
	s.count++
}

// Register acrescenta um coletor. O nome identifica o coletor nas métricas de saúde da coleta
// (hermes_metrics_collector_up), para que uma falha de coleta nunca passe por "zero".
func (r *Registry) Register(name string, c Collector) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.collectors = append(r.collectors, namedCollector{name: name, collect: c})
}

type family struct {
	name, help, kind string
	lines            []string
}

// Write escreve todas as métricas no formato de texto do Prometheus, em ordem determinística.
// Um coletor que falha não derruba a página: aparece com hermes_metrics_collector_up = 0 e as
// suas medidas ficam ausentes (ausência, e não zero, é o que os alertas observam).
func (r *Registry) Write(ctx context.Context, w io.Writer) error {
	r.mu.Lock()
	counters := make([]*CounterVec, 0, len(r.counters))
	for _, c := range r.counters {
		counters = append(counters, c)
	}
	histograms := make([]*HistogramVec, 0, len(r.histograms))
	for _, h := range r.histograms {
		histograms = append(histograms, h)
	}
	collectors := append([]namedCollector(nil), r.collectors...)
	r.mu.Unlock()

	families := map[string]*family{}
	add := func(name, help, kind, line string) {
		f, ok := families[name]
		if !ok {
			f = &family{name: name, help: help, kind: kind}
			families[name] = f
		}
		if line != "" {
			f.lines = append(f.lines, line)
		}
	}

	for _, c := range counters {
		add(c.name, c.help, "counter", "")
		c.mu.Lock()
		for key, value := range c.values {
			add(c.name, c.help, "counter", c.name+formatLabels(c.labels, splitKey(key, len(c.labels)))+" "+formatValue(value))
		}
		c.mu.Unlock()
	}

	for _, h := range histograms {
		add(h.name, h.help, "histogram", "")
		h.mu.Lock()
		for key, s := range h.series {
			values := splitKey(key, len(h.labels))
			var cumulative uint64
			var block strings.Builder
			for i, limit := range h.buckets {
				cumulative += s.counts[i]
				block.WriteString(h.name + "_bucket" +
					formatLabels(append(append([]string(nil), h.labels...), "le"), append(append([]string(nil), values...), formatValue(limit))) +
					" " + strconv.FormatUint(cumulative, 10) + "\n")
			}
			block.WriteString(h.name + "_bucket" +
				formatLabels(append(append([]string(nil), h.labels...), "le"), append(append([]string(nil), values...), "+Inf")) +
				" " + strconv.FormatUint(s.count, 10) + "\n")
			block.WriteString(h.name + "_sum" + formatLabels(h.labels, values) + " " + formatValue(s.sum) + "\n")
			block.WriteString(h.name + "_count" + formatLabels(h.labels, values) + " " + strconv.FormatUint(s.count, 10))
			add(h.name, h.help, "histogram", block.String())
		}
		h.mu.Unlock()
	}

	const upName = "hermes_metrics_collector_up"
	const upHelp = "1 se o coletor respondeu nesta coleta; 0 se falhou (as medidas dele ficam ausentes)."
	for _, nc := range collectors {
		samples, err := nc.collect(ctx)
		up := 1.0
		if err != nil {
			up = 0
		}
		add(upName, upHelp, "gauge", upName+formatLabels([]string{"collector"}, []string{nc.name})+" "+formatValue(up))
		if err != nil {
			continue
		}
		for _, s := range samples {
			kind := s.Type
			if kind == "" {
				kind = "gauge"
			}
			names := make([]string, len(s.Labels))
			values := make([]string, len(s.Labels))
			for i, l := range s.Labels {
				names[i], values[i] = l.Name, l.Value
			}
			add(s.Name, s.Help, kind, s.Name+formatLabels(names, values)+" "+formatValue(s.Value))
		}
	}

	names := make([]string, 0, len(families))
	for name := range families {
		names = append(names, name)
	}
	sort.Strings(names)
	var out strings.Builder
	for _, name := range names {
		f := families[name]
		fmt.Fprintf(&out, "# HELP %s %s\n# TYPE %s %s\n", f.name, escapeHelp(f.help), f.name, f.kind)
		sort.Strings(f.lines)
		for _, line := range f.lines {
			out.WriteString(line)
			out.WriteByte('\n')
		}
	}
	_, err := io.WriteString(w, out.String())
	return err
}

// Cached devolve um coletor que reaproveita o último resultado por ttl. Protege o banco de coletas
// muito frequentes (ou de alguém martelando /metrics): a consulta roda no máximo uma vez por ttl.
// Erros não são guardados: a coleta seguinte tenta de novo.
func Cached(ttl time.Duration, c Collector) Collector {
	var (
		mu      sync.Mutex
		at      time.Time
		samples []Sample
	)
	return func(ctx context.Context) ([]Sample, error) {
		mu.Lock()
		defer mu.Unlock()
		if !at.IsZero() && time.Since(at) < ttl {
			return samples, nil
		}
		fresh, err := c(ctx)
		if err != nil {
			return nil, err
		}
		samples, at = fresh, time.Now()
		return samples, nil
	}
}

func sameLabels(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func splitKey(key string, n int) []string {
	if n == 0 {
		return nil
	}
	return strings.SplitN(key, keySeparator, n)
}

func formatLabels(names, values []string) string {
	if len(names) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, name := range names {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(name)
		b.WriteString(`="`)
		b.WriteString(escapeLabel(values[i]))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

var (
	labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	helpEscaper  = strings.NewReplacer(`\`, `\\`, "\n", `\n`)
)

func escapeLabel(v string) string { return labelEscaper.Replace(v) }
func escapeHelp(v string) string  { return helpEscaper.Replace(v) }

func formatValue(v float64) string {
	switch {
	case math.IsInf(v, 1):
		return "+Inf"
	case math.IsInf(v, -1):
		return "-Inf"
	case math.IsNaN(v):
		return "NaN"
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

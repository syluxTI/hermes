// Package perftest guarda a regressão de desempenho das consultas quentes do Hermes.
//
// Não há código de produção aqui: os testes criam, por fixture, um volume representativo para
// um cliente isolado, medem as consultas com EXPLAIN (ANALYZE, BUFFERS) pelo papel de aplicação
// (a RLS participa do plano) e chamam os repositórios reais com limites de tempo folgados.
// O volume é removido ao fim, inclusive quando o teste falha. As medições que justificam os
// índices da migração 0027 estão em docs/performance/indices.md.
package perftest

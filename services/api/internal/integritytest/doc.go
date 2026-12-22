// Package integritytest guarda o teste transversal de integridade financeira da Fase 10: uma única
// história, contra o PostgreSQL real e com os serviços reais de cada pacote, que vai da importação de
// arquivos à exportação, conferindo em cada etapa que os totais por moeda fecham em decimal exato,
// que cada número exibido é reproduzível pelo drilldown e que todo registro financeiro aponta para
// seu registro bruto íntegro. O pacote não tem código de produção.
package integritytest

# Medição de 2026-12-22T17:00:29-03:00 · 60000 transações + 60000 movimentações no cliente principal · 5 execuções por consulta

> Saída bruta de `go test ./internal/perftest/` com `HERMES_PERF_REPORT`. Linhas de plano com mais de 240 caracteres
> (o filtro CASE da política de RLS) foram cortadas. Os UUIDs são de clientes de fixture, já removidos.


## tx_lista_cliente — Transações, 1ª página, escopo irrestrito + client_id

tx_lista_cliente                   mediana     0.41 ms (mín 0.35, máx 0.42) · planejamento 0.50 ms ·     57 buffers · Limit → Incremental Sort → Index Scan transactions_occurred_idx → Seq Scan companies → Seq Scan financial_accounts

```
Limit  (cost=1.55..61.21 rows=51 width=693) (actual time=0.152..0.247 rows=51 loops=1)
  Buffers: shared hit=57
  ->  Incremental Sort  (cost=1.55..17491.24 rows=14951 width=693) (actual time=0.152..0.244 rows=51 loops=1)
        Sort Key: t.occurred_at DESC, (COALESCE(t.source_sequence, '0'::bigint)) DESC, t.id DESC
        Presorted Key: t.occurred_at
        Full-sort Groups: 2  Sort Method: quicksort  Average Memory: 41kB  Peak Memory: 41kB
        Buffers: shared hit=57
        ->  Nested Loop Left Join  (cost=0.42..16818.45 rows=14951 width=693) (actual time=0.048..0.145 rows=52 loops=1)
              Join Filter: (fa.id = t.financial_account_id)
              Rows Removed by Join Filter: 208
              Buffers: shared hit=57
              ->  Nested Loop  (cost=0.42..15841.64 rows=14951 width=479) (actual time=0.035..0.088 rows=52 loops=1)
                    Join Filter: (co.id = t.company_id)
                    Buffers: shared hit=56
                    ->  Index Scan using transactions_occurred_idx on transactions t  (cost=0.42..15018.17 rows=29902 width=456) (actual time=0.024..0.064 rows=52 loops=1)
                          Index Cond: (client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid)
                          Filter: ((deleted_at IS NULL) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.clie …
                          Buffers: shared hit=55
                    ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.000..0.000 rows=1 loops=52)
                          Buffers: shared hit=1
                          ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.004..0.004 rows=1 loops=1)
                                Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, tru …
                                Buffers: shared hit=1
              ->  Materialize  (cost=0.00..1.18 rows=2 width=37) (actual time=0.000..0.000 rows=4 loops=52)
                    Buffers: shared hit=1
                    ->  Seq Scan on financial_accounts fa  (cost=0.00..1.17 rows=2 width=37) (actual time=0.005..0.006 rows=4 loops=1)
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
                          Buffers: shared hit=1
Planning:
  Buffers: shared hit=12
Planning Time: 0.441 ms
Execution Time: 0.421 ms
```

## tx_lista_cliente_cursor — Transações, página profunda por cursor, irrestrito + client_id

tx_lista_cliente_cursor            mediana    15.31 ms (mín 14.81, máx 15.58) · planejamento 0.49 ms ·  30462 buffers · Limit → Incremental Sort → Index Scan transactions_occurred_idx → Seq Scan companies → Seq Scan financial_accounts

```
Limit  (cost=2.64..117.64 rows=51 width=693) (actual time=15.054..15.059 rows=51 loops=1)
  Buffers: shared hit=30462
  ->  Incremental Sort  (cost=2.64..16692.12 rows=7401 width=693) (actual time=15.053..15.056 rows=51 loops=1)
        Sort Key: t.occurred_at DESC, (COALESCE(t.source_sequence, '0'::bigint)) DESC, t.id DESC
        Presorted Key: t.occurred_at
        Full-sort Groups: 1  Sort Method: quicksort  Average Memory: 58kB  Peak Memory: 58kB
        Pre-sorted Groups: 1  Sort Method: quicksort  Average Memory: 66kB  Peak Memory: 66kB
        Buffers: shared hit=30462
        ->  Nested Loop Left Join  (cost=0.42..16359.07 rows=7401 width=693) (actual time=14.706..14.840 rows=83 loops=1)
              Join Filter: (fa.id = t.financial_account_id)
              Buffers: shared hit=30462
              ->  Nested Loop  (cost=0.42..15874.94 rows=7401 width=479) (actual time=14.687..14.773 rows=83 loops=1)
                    Join Filter: (co.id = t.company_id)
                    Buffers: shared hit=30461
                    ->  Index Scan using transactions_occurred_idx on transactions t  (cost=0.42..15466.70 rows=14802 width=456) (actual time=14.649..14.715 rows=83 loops=1)
                          Index Cond: (client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid)
                          Filter: ((deleted_at IS NULL) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.clie …
                          Rows Removed by Filter: 30070
                          Buffers: shared hit=30460
                    ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.000..0.000 rows=1 loops=83)
                          Buffers: shared hit=1
                          ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.009..0.009 rows=1 loops=1)
                                Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, tru …
                                Buffers: shared hit=1
              ->  Materialize  (cost=0.00..1.18 rows=2 width=37) (actual time=0.000..0.000 rows=1 loops=83)
                    Buffers: shared hit=1
                    ->  Seq Scan on financial_accounts fa  (cost=0.00..1.17 rows=2 width=37) (actual time=0.004..0.004 rows=1 loops=1)
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
                          Buffers: shared hit=1
Planning:
  Buffers: shared hit=12
Planning Time: 0.422 ms
Execution Time: 15.288 ms
```

## tx_lista_restrito — Transações, 1ª página, carteira restrita sem filtro (só RLS)

tx_lista_restrito                  mediana     0.28 ms (mín 0.27, máx 0.33) · planejamento 0.36 ms ·     56 buffers · Limit → Index Scan transactions_listing_idx → Seq Scan companies → Seq Scan financial_accounts

```
Limit  (cost=0.42..58.62 rows=51 width=693) (actual time=0.050..0.153 rows=51 loops=1)
  Buffers: shared hit=56
  ->  Nested Loop Left Join  (cost=0.42..21399.91 rows=18750 width=693) (actual time=0.050..0.150 rows=51 loops=1)
        Join Filter: (fa.id = t.financial_account_id)
        Rows Removed by Join Filter: 51
        Buffers: shared hit=56
        ->  Nested Loop  (cost=0.42..20175.20 rows=18750 width=479) (actual time=0.031..0.100 rows=51 loops=1)
              Join Filter: (co.id = t.company_id)
              Buffers: shared hit=55
              ->  Index Scan using transactions_listing_idx on transactions t  (cost=0.42..19142.77 rows=37500 width=456) (actual time=0.019..0.076 rows=51 loops=1)
                    Filter: ((deleted_at IS NULL) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_sco …
                    Buffers: shared hit=54
              ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.000..0.000 rows=1 loops=51)
                    Buffers: shared hit=1
                    ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.004..0.004 rows=1 loops=1)
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
                          Buffers: shared hit=1
        ->  Materialize  (cost=0.00..1.18 rows=2 width=37) (actual time=0.000..0.000 rows=1 loops=51)
              Buffers: shared hit=1
              ->  Seq Scan on financial_accounts fa  (cost=0.00..1.17 rows=2 width=37) (actual time=0.003..0.006 rows=1 loops=1)
                    Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text …
                    Rows Removed by Filter: 3
                    Buffers: shared hit=1
Planning:
  Buffers: shared hit=12
Planning Time: 0.340 ms
Execution Time: 0.303 ms
```

## tx_lista_restrito_cursor — Transações, página profunda por cursor, carteira restrita sem filtro

tx_lista_restrito_cursor           mediana    36.41 ms (mín 36.21, máx 36.68) · planejamento 0.47 ms ·  38106 buffers · Limit → Index Scan transactions_listing_idx → Seq Scan companies → Seq Scan financial_accounts

```
Limit  (cost=0.42..114.83 rows=51 width=693) (actual time=35.950..36.054 rows=51 loops=1)
  Buffers: shared hit=38106
  ->  Nested Loop Left Join  (cost=0.42..20823.80 rows=9282 width=693) (actual time=35.949..36.050 rows=51 loops=1)
        Join Filter: (fa.id = t.financial_account_id)
        Buffers: shared hit=38106
        ->  Nested Loop  (cost=0.42..20216.93 rows=9282 width=479) (actual time=35.930..36.002 rows=51 loops=1)
              Join Filter: (co.id = t.company_id)
              Buffers: shared hit=38105
              ->  Index Scan using transactions_listing_idx on transactions t  (cost=0.42..19705.27 rows=18563 width=456) (actual time=35.891..35.951 rows=51 loops=1)
                    Filter: ((deleted_at IS NULL) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_sco …
                    Rows Removed by Filter: 37734
                    Buffers: shared hit=38104
              ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.001..0.001 rows=1 loops=51)
                    Buffers: shared hit=1
                    ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.012..0.013 rows=1 loops=1)
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
                          Buffers: shared hit=1
        ->  Materialize  (cost=0.00..1.18 rows=2 width=37) (actual time=0.000..0.000 rows=1 loops=51)
              Buffers: shared hit=1
              ->  Seq Scan on financial_accounts fa  (cost=0.00..1.17 rows=2 width=37) (actual time=0.008..0.008 rows=1 loops=1)
                    Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text …
                    Buffers: shared hit=1
Planning:
  Buffers: shared hit=12
Planning Time: 0.489 ms
Execution Time: 36.227 ms
```

## tx_lista_global — Transações, 1ª página, irrestrito sem filtro (todos os clientes)

tx_lista_global                    mediana     0.27 ms (mín 0.26, máx 0.28) · planejamento 0.39 ms ·     56 buffers · Limit → Index Scan transactions_listing_idx → Seq Scan companies → Seq Scan financial_accounts

```
Limit  (cost=0.42..58.62 rows=51 width=693) (actual time=0.049..0.143 rows=51 loops=1)
  Buffers: shared hit=56
  ->  Nested Loop Left Join  (cost=0.42..21399.91 rows=18750 width=693) (actual time=0.048..0.139 rows=51 loops=1)
        Join Filter: (fa.id = t.financial_account_id)
        Rows Removed by Join Filter: 204
        Buffers: shared hit=56
        ->  Nested Loop  (cost=0.42..20175.20 rows=18750 width=479) (actual time=0.034..0.083 rows=51 loops=1)
              Join Filter: (co.id = t.company_id)
              Buffers: shared hit=55
              ->  Index Scan using transactions_listing_idx on transactions t  (cost=0.42..19142.77 rows=37500 width=456) (actual time=0.018..0.056 rows=51 loops=1)
                    Filter: ((deleted_at IS NULL) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_sco …
                    Buffers: shared hit=54
              ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.000..0.000 rows=1 loops=51)
                    Buffers: shared hit=1
                    ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.004..0.004 rows=1 loops=1)
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
                          Buffers: shared hit=1
        ->  Materialize  (cost=0.00..1.18 rows=2 width=37) (actual time=0.000..0.000 rows=4 loops=51)
              Buffers: shared hit=1
              ->  Seq Scan on financial_accounts fa  (cost=0.00..1.17 rows=2 width=37) (actual time=0.003..0.004 rows=4 loops=1)
                    Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text …
                    Buffers: shared hit=1
Planning:
  Buffers: shared hit=12
Planning Time: 0.409 ms
Execution Time: 0.289 ms
```

## tx_lista_filtros — Transações com período de 30 dias, sentido e situação de conciliação

tx_lista_filtros                   mediana     2.07 ms (mín 2.05, máx 2.09) · planejamento 0.42 ms ·    200 buffers · Limit → Sort → Bitmap Heap Scan transactions → Bitmap Index Scan transactions_listing_idx → Bitmap Index Scan transactions …

```
Limit  (cost=1734.83..1734.95 rows=51 width=693) (actual time=1.822..1.827 rows=51 loops=1)
  Buffers: shared hit=200
  ->  Sort  (cost=1734.83..1735.06 rows=94 width=693) (actual time=1.821..1.823 rows=51 loops=1)
        Sort Key: t.occurred_at DESC, (COALESCE(t.source_sequence, '0'::bigint)) DESC, t.id DESC
        Sort Method: top-N heapsort  Memory: 71kB
        Buffers: shared hit=200
        ->  Nested Loop Left Join  (cost=348.04..1731.75 rows=94 width=693) (actual time=0.859..1.464 rows=374 loops=1)
              Buffers: shared hit=200
              ->  Nested Loop  (cost=347.90..1725.03 rows=94 width=479) (actual time=0.843..1.211 rows=374 loops=1)
                    Buffers: shared hit=198
                    ->  Bitmap Heap Scan on transactions t  (cost=347.76..1719.66 rows=189 width=456) (actual time=0.824..1.072 rows=374 loops=1)
                          Recheck Cond: ((occurred_at >= '2026-10-23 03:00:00+00'::timestamp with time zone) AND (occurred_at < '2026-11-23 03:00:00+00'::timestamp with time zone) AND (client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uui …
                          Filter: ((direction = ANY ('{inflow}'::text[])) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current …
                          Rows Removed by Filter: 124
                          Heap Blocks: exact=158
                          Buffers: shared hit=196
                          ->  BitmapAnd  (cost=347.76..347.76 rows=506 width=0) (actual time=0.802..0.803 rows=0 loops=1)
                                Buffers: shared hit=38
                                ->  Bitmap Index Scan on transactions_listing_idx  (cost=0.00..144.51 rows=3209 width=0) (actual time=0.146..0.146 rows=3150 loops=1)
                                      Index Cond: ((occurred_at >= '2026-10-23 03:00:00+00'::timestamp with time zone) AND (occurred_at < '2026-11-23 03:00:00+00'::timestamp with time zone))
                                      Buffers: shared hit=27
                                ->  Bitmap Index Scan on transactions_reconciliation_idx  (cost=0.00..202.91 rows=11831 width=0) (actual time=0.616..0.616 rows=12000 loops=1)
                                      Index Cond: ((client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND (reconciliation_status = ANY ('{awaiting_review,divergent}'::text[])))
                                      Buffers: shared hit=11
                    ->  Memoize  (cost=0.14..0.32 rows=1 width=39) (actual time=0.000..0.000 rows=1 loops=374)
                          Cache Key: t.company_id
                          Cache Mode: logical
                          Hits: 373  Misses: 1  Evictions: 0  Overflows: 0  Memory Usage: 1kB
                          Buffers: shared hit=2
                          ->  Index Scan using companies_pkey on companies co  (cost=0.13..0.31 rows=1 width=39) (actual time=0.015..0.015 rows=1 loops=1)
                                Index Cond: (id = t.company_id)
                                Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, tru …
                                Buffers: shared hit=2
              ->  Memoize  (cost=0.14..0.34 rows=1 width=37) (actual time=0.000..0.000 rows=1 loops=374)
                    Cache Key: t.financial_account_id
                    Cache Mode: logical
                    Hits: 373  Misses: 1  Evictions: 0  Overflows: 0  Memory Usage: 1kB
                    Buffers: shared hit=2
                    ->  Index Scan using financial_accounts_pkey on financial_accounts fa  (cost=0.13..0.33 rows=1 width=37) (actual time=0.011..0.011 rows=1 loops=1)
                          Index Cond: (id = t.financial_account_id)
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
                          Buffers: shared hit=2
Planning:
  Buffers: shared hit=12
Planning Time: 0.426 ms
Execution Time: 2.072 ms
```

## tx_lista_conta — Transações de uma conta financeira, 1ª página

tx_lista_conta                     mediana     0.60 ms (mín 0.58, máx 0.67) · planejamento 0.35 ms ·     88 buffers · Limit → Incremental Sort → Index Scan transactions_account_idx → Seq Scan companies → Seq Scan financial_accounts

```
Limit  (cost=1.54..60.63 rows=51 width=693) (actual time=0.416..0.421 rows=51 loops=1)
  Buffers: shared hit=88
  ->  Incremental Sort  (cost=1.54..12424.55 rows=10723 width=693) (actual time=0.415..0.417 rows=51 loops=1)
        Sort Key: t.occurred_at DESC, (COALESCE(t.source_sequence, '0'::bigint)) DESC, t.id DESC
        Presorted Key: t.occurred_at
        Full-sort Groups: 1  Sort Method: quicksort  Average Memory: 58kB  Peak Memory: 58kB
        Pre-sorted Groups: 1  Sort Method: quicksort  Average Memory: 67kB  Peak Memory: 67kB
        Buffers: shared hit=88
        ->  Nested Loop Left Join  (cost=0.42..11942.01 rows=10723 width=693) (actual time=0.041..0.158 rows=84 loops=1)
              Buffers: shared hit=88
              ->  Nested Loop  (cost=0.42..11404.68 rows=10723 width=479) (actual time=0.029..0.103 rows=84 loops=1)
                    Join Filter: (co.id = t.company_id)
                    Buffers: shared hit=87
                    ->  Index Scan using transactions_account_idx on transactions t  (cost=0.42..10813.75 rows=21446 width=456) (actual time=0.018..0.073 rows=84 loops=1)
                          Index Cond: ((client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND (financial_account_id = 'e8cd6e7e-1929-4364-aca0-68b7b20773a4'::uuid))
                          Filter: ((deleted_at IS NULL) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.clie …
                          Buffers: shared hit=86
                    ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.000..0.000 rows=1 loops=84)
                          Buffers: shared hit=1
                          ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.004..0.004 rows=1 loops=1)
                                Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, tru …
                                Buffers: shared hit=1
              ->  Materialize  (cost=0.00..1.18 rows=1 width=37) (actual time=0.000..0.000 rows=1 loops=84)
                    Buffers: shared hit=1
                    ->  Seq Scan on financial_accounts fa  (cost=0.00..1.18 rows=1 width=37) (actual time=0.003..0.003 rows=1 loops=1)
                          Filter: ((id = 'e8cd6e7e-1929-4364-aca0-68b7b20773a4'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COA …
                          Buffers: shared hit=1
Planning:
  Buffers: shared hit=6
Planning Time: 0.318 ms
Execution Time: 0.632 ms
```

## tx_lista_ingestao — Transações de uma importação (drilldown da ingestão), 1ª página

tx_lista_ingestao                  mediana     0.34 ms (mín 0.33, máx 0.34) · planejamento 0.38 ms ·     57 buffers · Limit → Incremental Sort → Index Scan transactions_occurred_idx → Seq Scan companies → Seq Scan financial_accounts

```
Limit  (cost=1.82..75.13 rows=51 width=693) (actual time=0.148..0.196 rows=51 loops=1)
  Buffers: shared hit=57
  ->  Incremental Sort  (cost=1.82..17140.21 rows=11922 width=693) (actual time=0.148..0.192 rows=51 loops=1)
        Sort Key: t.occurred_at DESC, (COALESCE(t.source_sequence, '0'::bigint)) DESC, t.id DESC
        Presorted Key: t.occurred_at
        Full-sort Groups: 2  Sort Method: quicksort  Average Memory: 41kB  Peak Memory: 41kB
        Buffers: shared hit=57
        ->  Nested Loop Left Join  (cost=0.42..16603.72 rows=11922 width=693) (actual time=0.049..0.141 rows=52 loops=1)
              Join Filter: (fa.id = t.financial_account_id)
              Rows Removed by Join Filter: 208
              Buffers: shared hit=57
              ->  Nested Loop  (cost=0.42..15824.57 rows=11922 width=479) (actual time=0.035..0.085 rows=52 loops=1)
                    Join Filter: (co.id = t.company_id)
                    Buffers: shared hit=56
                    ->  Index Scan using transactions_occurred_idx on transactions t  (cost=0.42..15167.68 rows=23844 width=456) (actual time=0.024..0.061 rows=52 loops=1)
                          Index Cond: (client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid)
                          Filter: ((deleted_at IS NULL) AND (ingestion_id = '84136d79-4c7b-e88e-9c34-3dcbe52ea104'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (clie …
                          Buffers: shared hit=55
                    ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.000..0.000 rows=1 loops=52)
                          Buffers: shared hit=1
                          ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.006..0.006 rows=1 loops=1)
                                Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, tru …
                                Buffers: shared hit=1
              ->  Materialize  (cost=0.00..1.18 rows=2 width=37) (actual time=0.000..0.000 rows=4 loops=52)
                    Buffers: shared hit=1
                    ->  Seq Scan on financial_accounts fa  (cost=0.00..1.17 rows=2 width=37) (actual time=0.003..0.004 rows=4 loops=1)
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
                          Buffers: shared hit=1
Planning:
  Buffers: shared hit=12
Planning Time: 0.461 ms
Execution Time: 0.365 ms
```

## tx_lista_busca — Transações com busca textual (ILIKE em quatro colunas)

tx_lista_busca                     mediana    51.08 ms (mín 49.43, máx 65.00) · planejamento 0.61 ms ·   3263 buffers · Limit → Sort → Seq Scan transactions → Seq Scan companies → Seq Scan financial_accounts

```
Limit  (cost=7388.90..7388.91 rows=4 width=693) (actual time=57.651..57.656 rows=11 loops=1)
  Buffers: shared hit=3263
  ->  Sort  (cost=7388.90..7388.91 rows=4 width=693) (actual time=57.649..57.652 rows=11 loops=1)
        Sort Key: t.occurred_at DESC, (COALESCE(t.source_sequence, '0'::bigint)) DESC, t.id DESC
        Sort Method: quicksort  Memory: 30kB
        Buffers: shared hit=3263
        ->  Nested Loop Left Join  (cost=0.00..7388.86 rows=4 width=693) (actual time=3.671..57.621 rows=11 loops=1)
              Join Filter: (fa.id = t.financial_account_id)
              Rows Removed by Join Filter: 4
              Buffers: shared hit=3263
              ->  Nested Loop  (cost=0.00..7387.43 rows=4 width=479) (actual time=3.649..57.569 rows=11 loops=1)
                    Join Filter: (co.id = t.company_id)
                    Buffers: shared hit=3262
                    ->  Seq Scan on transactions t  (cost=0.00..7386.00 rows=9 width=456) (actual time=3.594..57.502 rows=11 loops=1)
                          Filter: ((deleted_at IS NULL) AND (client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_ …
                          Rows Removed by Filter: 74989
                          Buffers: shared hit=3261
                    ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.005..0.005 rows=1 loops=11)
                          Buffers: shared hit=1
                          ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.022..0.022 rows=1 loops=1)
                                Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, tru …
                                Buffers: shared hit=1
              ->  Materialize  (cost=0.00..1.18 rows=2 width=37) (actual time=0.001..0.002 rows=1 loops=11)
                    Buffers: shared hit=1
                    ->  Seq Scan on financial_accounts fa  (cost=0.00..1.17 rows=2 width=37) (actual time=0.006..0.011 rows=4 loops=1)
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
                          Buffers: shared hit=1
Planning:
  Buffers: shared hit=12
Planning Time: 0.740 ms
Execution Time: 57.834 ms
```

## tx_lista_por_valor — Transações ordenadas por valor bruto (sort=-gross_amount)

tx_lista_por_valor                 mediana   105.29 ms (mín 104.33, máx 112.33) · planejamento 0.52 ms ·   3263 buffers · Limit → Sort → Seq Scan transactions → Seq Scan companies → Seq Scan financial_accounts

```
Limit  (cost=7936.09..7936.22 rows=51 width=699) (actual time=110.263..110.270 rows=51 loops=1)
  Buffers: shared hit=3263
  ->  Sort  (cost=7936.09..7973.47 rows=14951 width=699) (actual time=110.261..110.266 rows=51 loops=1)
        Sort Key: t.gross_amount DESC, (COALESCE(t.source_sequence, '0'::bigint)) DESC, t.id DESC
        Sort Method: top-N heapsort  Memory: 77kB
        Buffers: shared hit=3263
        ->  Hash Left Join  (cost=2.39..7437.30 rows=14951 width=699) (actual time=0.056..77.068 rows=60000 loops=1)
              Hash Cond: (t.financial_account_id = fa.id)
              Buffers: shared hit=3263
              ->  Hash Join  (cost=1.19..6798.86 rows=14951 width=479) (actual time=0.035..46.265 rows=60000 loops=1)
                    Hash Cond: (t.company_id = co.id)
                    Buffers: shared hit=3262
                    ->  Seq Scan on transactions t  (cost=0.00..6636.00 rows=29902 width=456) (actual time=0.013..34.489 rows=60000 loops=1)
                          Filter: ((deleted_at IS NULL) AND (client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_ …
                          Rows Removed by Filter: 15000
                          Buffers: shared hit=3261
                    ->  Hash  (cost=1.17..1.17 rows=2 width=39) (actual time=0.017..0.017 rows=4 loops=1)
                          Buckets: 1024  Batches: 1  Memory Usage: 9kB
                          Buffers: shared hit=1
                          ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.007..0.008 rows=4 loops=1)
                                Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, tru …
                                Buffers: shared hit=1
              ->  Hash  (cost=1.17..1.17 rows=2 width=37) (actual time=0.012..0.013 rows=4 loops=1)
                    Buckets: 1024  Batches: 1  Memory Usage: 9kB
                    Buffers: shared hit=1
                    ->  Seq Scan on financial_accounts fa  (cost=0.00..1.17 rows=2 width=37) (actual time=0.004..0.005 rows=4 loops=1)
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
                          Buffers: shared hit=1
Planning:
  Buffers: shared hit=12
Planning Time: 0.503 ms
Execution Time: 110.478 ms
```

## tx_resumo_cliente — Resumo do razão por moeda e sentido, cliente inteiro

tx_resumo_cliente                  mediana    88.08 ms (mín 76.46, máx 105.51) · planejamento 0.53 ms ·   3261 buffers · Sort → Aggregate → Seq Scan transactions

```
Sort  (cost=7533.35..7533.36 rows=4 width=243) (actual time=47.496..47.498 rows=3 loops=1)
  Sort Key: currency, direction
  Sort Method: quicksort  Memory: 25kB
  Buffers: shared hit=3261
  ->  HashAggregate  (cost=7533.06..7533.31 rows=4 width=243) (actual time=47.473..47.478 rows=3 loops=1)
        Group Key: currency, direction
        Batches: 1  Memory Usage: 24kB
        Buffers: shared hit=3261
        ->  Seq Scan on transactions t  (cost=0.00..6636.00 rows=29902 width=69) (actual time=0.011..31.900 rows=60000 loops=1)
              Filter: ((deleted_at IS NULL) AND (client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL)  …
              Rows Removed by Filter: 15000
              Buffers: shared hit=3261
Planning:
  Buffers: shared hit=11
Planning Time: 0.288 ms
Execution Time: 47.616 ms
```

## tx_resumo_mes — Resumo do razão em um período de 30 dias

tx_resumo_mes                      mediana     1.92 ms (mín 1.88, máx 2.05) · planejamento 0.27 ms ·    219 buffers · Sort → Aggregate → Bitmap Heap Scan transactions → Bitmap Index Scan transactions_occurred_idx

```
Sort  (cost=3600.38..3600.39 rows=4 width=123) (actual time=1.918..1.919 rows=3 loops=1)
  Sort Key: currency, direction
  Sort Method: quicksort  Memory: 25kB
  Buffers: shared hit=219
  ->  HashAggregate  (cost=3600.21..3600.34 rows=4 width=123) (actual time=1.899..1.902 rows=3 loops=1)
        Group Key: currency, direction
        Batches: 1  Memory Usage: 24kB
        Buffers: shared hit=219
        ->  Bitmap Heap Scan on transactions t  (cost=240.72..3581.02 rows=1279 width=23) (actual time=0.174..1.335 rows=2505 loops=1)
              Recheck Cond: ((client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND (occurred_at >= '2026-10-23 03:00:00+00'::timestamp with time zone) AND (occurred_at < '2026-11-23 03:00:00+00'::timestamp with time zone))
              Filter: ((deleted_at IS NULL) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::t …
              Heap Blocks: exact=189
              Buffers: shared hit=219
              ->  Bitmap Index Scan on transactions_occurred_idx  (cost=0.00..240.41 rows=2559 width=0) (actual time=0.141..0.142 rows=2505 loops=1)
                    Index Cond: ((client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND (occurred_at >= '2026-10-23 03:00:00+00'::timestamp with time zone) AND (occurred_at < '2026-11-23 03:00:00+00'::timestamp with time zone))
                    Buffers: shared hit=30
Planning:
  Buffers: shared hit=11
Planning Time: 0.368 ms
Execution Time: 2.050 ms
```

## dash_visao_geral_mes — Dashboard: contagem e cobertura de transações do período

dash_visao_geral_mes               mediana     1.66 ms (mín 1.51, máx 1.69) · planejamento 0.19 ms ·    219 buffers · Aggregate → Bitmap Heap Scan transactions → Bitmap Index Scan transactions_occurred_idx

```
Aggregate  (cost=3609.80..3609.81 rows=1 width=40) (actual time=1.502..1.504 rows=1 loops=1)
  Buffers: shared hit=219
  ->  Bitmap Heap Scan on transactions t  (cost=240.72..3581.02 rows=1279 width=33) (actual time=0.157..1.184 rows=2505 loops=1)
        Recheck Cond: ((client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND (occurred_at >= '2026-10-23 03:00:00+00'::timestamp with time zone) AND (occurred_at < '2026-11-23 03:00:00+00'::timestamp with time zone))
        Filter: ((deleted_at IS NULL) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, t …
        Heap Blocks: exact=189
        Buffers: shared hit=219
        ->  Bitmap Index Scan on transactions_occurred_idx  (cost=0.00..240.41 rows=2559 width=0) (actual time=0.138..0.139 rows=2505 loops=1)
              Index Cond: ((client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND (occurred_at >= '2026-10-23 03:00:00+00'::timestamp with time zone) AND (occurred_at < '2026-11-23 03:00:00+00'::timestamp with time zone))
              Buffers: shared hit=30
Planning Time: 0.167 ms
Execution Time: 1.569 ms
```

## dash_serie_cliente — Dashboard: série temporal mensal por moeda, cliente inteiro

dash_serie_cliente                 mediana    74.61 ms (mín 73.39, máx 89.37) · planejamento 0.19 ms ·   3261 buffers · Sort → Aggregate → Seq Scan transactions

```
Sort  (cost=9141.50..9182.72 rows=16489 width=112) (actual time=74.845..74.848 rows=50 loops=1)
  Sort Key: ((currency)::text), (to_char(date_trunc('month'::text, (occurred_at AT TIME ZONE 'America/Sao_Paulo'::text)), 'YYYY-MM-DD'::text))
  Sort Method: quicksort  Memory: 27kB
  Buffers: shared hit=3261
  ->  HashAggregate  (cost=7533.06..7986.51 rows=16489 width=112) (actual time=74.721..74.792 rows=50 loops=1)
        Group Key: (currency)::text, to_char(date_trunc('month'::text, (occurred_at AT TIME ZONE 'America/Sao_Paulo'::text)), 'YYYY-MM-DD'::text)
        Batches: 1  Memory Usage: 801kB
        Buffers: shared hit=3261
        ->  Seq Scan on transactions t  (cost=0.00..6935.02 rows=29902 width=77) (actual time=0.023..60.251 rows=60000 loops=1)
              Filter: ((deleted_at IS NULL) AND (client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL)  …
              Rows Removed by Filter: 15000
              Buffers: shared hit=3261
Planning Time: 0.184 ms
Execution Time: 75.582 ms
```

## dash_contas_sem_dados — Dashboard: contas ativas sem transação nem movimentação no período

dash_contas_sem_dados              mediana     0.19 ms (mín 0.17, máx 0.22) · planejamento 0.54 ms ·     17 buffers · Aggregate → Sort → Seq Scan financial_accounts → Index Scan transactions_account_idx → Index Only Scan financial_movements …

```
Aggregate  (cost=58.66..58.67 rows=1 width=40) (actual time=0.085..0.085 rows=1 loops=1)
  Buffers: shared hit=17
  ->  Sort  (cost=58.65..58.65 rows=1 width=21) (actual time=0.083..0.084 rows=0 loops=1)
        Sort Key: fa.display_name
        Sort Method: quicksort  Memory: 25kB
        Buffers: shared hit=17
        ->  Nested Loop Anti Join  (cost=0.83..58.64 rows=1 width=21) (actual time=0.070..0.071 rows=0 loops=1)
              Buffers: shared hit=17
              ->  Nested Loop Anti Join  (cost=0.42..25.91 rows=1 width=37) (actual time=0.070..0.070 rows=0 loops=1)
                    Buffers: shared hit=17
                    ->  Seq Scan on financial_accounts fa  (cost=0.00..1.19 rows=1 width=37) (actual time=0.012..0.013 rows=1 loops=1)
                          Filter: ((deleted_at IS NULL) AND (status = 'active'::text) AND (client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all': …
                          Rows Removed by Filter: 3
                          Buffers: shared hit=1
                    ->  Index Scan using transactions_account_idx on transactions t  (cost=0.42..5839.35 rows=720 width=16) (actual time=0.056..0.056 rows=1 loops=1)
                          Index Cond: ((financial_account_id = fa.id) AND (occurred_at >= '2026-10-23 03:00:00+00'::timestamp with time zone) AND (occurred_at < '2026-11-23 03:00:00+00'::timestamp with time zone))
                          Filter: ((deleted_at IS NULL) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.clie …
                          Buffers: shared hit=16
              ->  Index Only Scan using financial_movements_account_idx on financial_movements m  (cost=0.42..8514.68 rows=526 width=16) (never executed)
                    Index Cond: ((financial_account_id = fa.id) AND (occurred_at >= '2026-10-23 03:00:00+00'::timestamp with time zone) AND (occurred_at < '2026-11-23 03:00:00+00'::timestamp with time zone))
                    Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text …
                    Heap Fetches: 0
Planning:
  Buffers: shared hit=6
Planning Time: 0.522 ms
Execution Time: 0.172 ms
```

## dash_indicadores_mes — Dashboard: indicadores de transações por moeda no período

dash_indicadores_mes               mediana     2.56 ms (mín 1.95, máx 3.67) · planejamento 0.30 ms ·    219 buffers · Sort → Aggregate → Bitmap Heap Scan transactions → Bitmap Index Scan transactions_occurred_idx

```
Sort  (cost=3625.85..3625.86 rows=2 width=124) (actual time=2.023..2.024 rows=2 loops=1)
  Sort Key: currency
  Sort Method: quicksort  Memory: 25kB
  Buffers: shared hit=219
  ->  HashAggregate  (cost=3625.79..3625.84 rows=2 width=124) (actual time=2.005..2.007 rows=2 loops=1)
        Group Key: currency
        Batches: 1  Memory Usage: 24kB
        Buffers: shared hit=219
        ->  Bitmap Heap Scan on transactions t  (cost=240.72..3581.02 rows=1279 width=31) (actual time=0.168..1.357 rows=2505 loops=1)
              Recheck Cond: ((client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND (occurred_at >= '2026-10-23 03:00:00+00'::timestamp with time zone) AND (occurred_at < '2026-11-23 03:00:00+00'::timestamp with time zone))
              Filter: ((deleted_at IS NULL) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::t …
              Heap Blocks: exact=189
              Buffers: shared hit=219
              ->  Bitmap Index Scan on transactions_occurred_idx  (cost=0.00..240.41 rows=2559 width=0) (actual time=0.141..0.141 rows=2505 loops=1)
                    Index Cond: ((client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND (occurred_at >= '2026-10-23 03:00:00+00'::timestamp with time zone) AND (occurred_at < '2026-11-23 03:00:00+00'::timestamp with time zone))
                    Buffers: shared hit=30
Planning Time: 0.236 ms
Execution Time: 2.144 ms
```

## dash_divergencias_mes — Dashboard (Fase 6): valores divergentes no período, por moeda

dash_divergencias_mes              mediana    76.05 ms (mín 74.66, máx 78.19) · planejamento 1.05 ms ·  36644 buffers · Aggregate → Sort → Index Scan reconciliation_items_run_status_idx → Aggregate → Bitmap Heap Scan reconciliation_item_mem …

```
GroupAggregate  (cost=176510.80..176513.32 rows=1 width=80) (actual time=71.937..71.941 rows=1 loops=1)
  Group Key: ((x.currency)::text)
  Buffers: shared hit=36644
  ->  Sort  (cost=176510.80..176511.22 rows=167 width=52) (actual time=71.888..71.895 rows=126 loops=1)
        Sort Key: ((x.currency)::text)
        Sort Method: quicksort  Memory: 27kB
        Buffers: shared hit=36644
        ->  Index Scan using reconciliation_items_run_status_idx on reconciliation_items x  (cost=0.29..176504.63 rows=167 width=52) (actual time=35.611..71.820 rows=126 loops=1)
              Index Cond: ((client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND (status = ANY ('{divergent,critical_inconsistency}'::text[])))
              Filter: (active AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
              Rows Removed by Filter: 2874
              Buffers: shared hit=36644
              SubPlan 1
                ->  Aggregate  (cost=29.05..29.07 rows=1 width=4) (actual time=0.011..0.011 rows=1 loops=3000)
                      Buffers: shared hit=33050
                      ->  Nested Loop Left Join  (cost=5.14..29.05 rows=1 width=16) (actual time=0.006..0.010 rows=2 loops=3000)
                            Buffers: shared hit=33050
                            ->  Nested Loop Left Join  (cost=4.72..20.58 rows=1 width=24) (actual time=0.006..0.007 rows=2 loops=3000)
                                  Buffers: shared hit=21050
                                  ->  Bitmap Heap Scan on reconciliation_item_members mb  (cost=4.31..12.11 rows=1 width=32) (actual time=0.002..0.003 rows=2 loops=3000)
                                        Recheck Cond: (item_id = x.id)
                                        Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::t …
                                        Heap Blocks: exact=3050
                                        Buffers: shared hit=9050
                                        ->  Bitmap Index Scan on reconciliation_item_members_item_idx  (cost=0.00..4.30 rows=2 width=0) (actual time=0.002..0.002 rows=2 loops=3000)
                                              Index Cond: (item_id = x.id)
                                              Buffers: shared hit=6000
                                  ->  Index Scan using transactions_id_client_unique on transactions t  (cost=0.42..8.47 rows=1 width=24) (actual time=0.001..0.001 rows=0 loops=6000)
                                        Index Cond: (id = mb.transaction_id)
                                        Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::t …
                                        Buffers: shared hit=12000
                            ->  Index Scan using financial_movements_id_client_unique on financial_movements m  (cost=0.42..8.47 rows=1 width=24) (actual time=0.001..0.001 rows=0 loops=6000)
                                  Index Cond: (id = mb.movement_id)
                                  Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, t …
                                  Buffers: shared hit=12000
              SubPlan 2
                ->  Aggregate  (cost=29.05..29.07 rows=1 width=4) (actual time=0.007..0.007 rows=1 loops=252)
                      Buffers: shared hit=2775
                      ->  Nested Loop Left Join  (cost=5.14..29.05 rows=1 width=16) (actual time=0.004..0.006 rows=2 loops=252)
                            Buffers: shared hit=2775
                            ->  Nested Loop Left Join  (cost=4.72..20.58 rows=1 width=24) (actual time=0.004..0.004 rows=2 loops=252)
                                  Buffers: shared hit=1767
                                  ->  Bitmap Heap Scan on reconciliation_item_members mb_1  (cost=4.31..12.11 rows=1 width=32) (actual time=0.002..0.002 rows=2 loops=252)
                                        Recheck Cond: (item_id = x.id)
                                        Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::t …
                                        Heap Blocks: exact=255
                                        Buffers: shared hit=759
                                        ->  Bitmap Index Scan on reconciliation_item_members_item_idx  (cost=0.00..4.30 rows=2 width=0) (actual time=0.001..0.001 rows=2 loops=252)
                                              Index Cond: (item_id = x.id)
                                              Buffers: shared hit=504
                                  ->  Index Scan using transactions_id_client_unique on transactions t_1  (cost=0.42..8.47 rows=1 width=24) (actual time=0.001..0.001 rows=0 loops=504)
                                        Index Cond: (id = mb_1.transaction_id)
                                        Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::t …
                                        Buffers: shared hit=1008
                            ->  Index Scan using financial_movements_id_client_unique on financial_movements m_1  (cost=0.42..8.47 rows=1 width=24) (actual time=0.001..0.001 rows=0 loops=504)
                                  Index Cond: (id = mb_1.movement_id)
                                  Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, t …
                                  Buffers: shared hit=1008
Planning:
  Buffers: shared hit=32
Planning Time: 1.139 ms
JIT:
  Functions: 63
  Options: Inlining false, Optimization false, Expressions true, Deforming true
  Timing: Generation 3.930 ms (Deform 1.816 ms), Inlining 0.000 ms, Optimization 1.611 ms, Emission 33.706 ms, Total 39.247 ms
Execution Time: 76.292 ms
```

## dash_auditado — Dashboard (Fase 7): valores auditados por moeda

dash_auditado                      mediana    11.98 ms (mín 11.57, máx 21.07) · planejamento 0.32 ms ·    885 buffers · Sort → Aggregate → Index Scan audits_id_client_unique → Seq Scan audit_findings

```
Sort  (cost=1753.70..1753.71 rows=1 width=80) (actual time=11.736..11.737 rows=1 loops=1)
  Sort Key: ((x.currency)::text)
  Sort Method: quicksort  Memory: 25kB
  Buffers: shared hit=885
  ->  HashAggregate  (cost=1753.67..1753.69 rows=1 width=80) (actual time=11.717..11.719 rows=1 loops=1)
        Group Key: (x.currency)::text
        Batches: 1  Memory Usage: 24kB
        Buffers: shared hit=885
        ->  Nested Loop  (cost=0.12..1678.67 rows=7500 width=37) (actual time=0.050..9.497 rows=15000 loops=1)
              Join Filter: (au.id = x.audit_id)
              Buffers: shared hit=885
              ->  Index Scan using audits_id_client_unique on audits au  (cost=0.12..8.17 rows=1 width=16) (actual time=0.033..0.036 rows=1 loops=1)
                    Filter: ((status = ANY ('{approved,closed}'::text[])) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current …
                    Buffers: shared hit=2
              ->  Seq Scan on audit_findings x  (cost=0.00..1558.00 rows=7500 width=25) (actual time=0.014..7.421 rows=15000 loops=1)
                    Filter: (active AND (client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN fal …
                    Buffers: shared hit=883
Planning Time: 0.303 ms
Execution Time: 11.870 ms
```

## dash_recuperavel — Dashboard (Fase 7): vazamento validado por moeda

dash_recuperavel                   mediana     2.81 ms (mín 2.66, máx 3.15) · planejamento 0.18 ms ·    473 buffers · Sort → Aggregate → Bitmap Heap Scan leakage_findings → Bitmap Index Scan leakage_findings_stage_idx

```
Sort  (cost=736.85..736.85 rows=1 width=80) (actual time=2.487..2.488 rows=1 loops=1)
  Sort Key: ((currency)::text)
  Sort Method: quicksort  Memory: 25kB
  Buffers: shared hit=473
  ->  HashAggregate  (cost=736.82..736.84 rows=1 width=80) (actual time=2.474..2.475 rows=1 loops=1)
        Group Key: (currency)::text
        Batches: 1  Memory Usage: 24kB
        Buffers: shared hit=473
        ->  Bitmap Heap Scan on leakage_findings x  (cost=66.25..718.07 rows=1875 width=37) (actual time=0.209..1.966 rows=3750 loops=1)
              Recheck Cond: ((client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND (stage = 'validated'::text))
              Filter: (active AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
              Heap Blocks: exact=469
              Buffers: shared hit=473
              ->  Bitmap Index Scan on leakage_findings_stage_idx  (cost=0.00..65.78 rows=3750 width=0) (actual time=0.159..0.159 rows=3750 loops=1)
                    Index Cond: ((client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND (stage = 'validated'::text))
                    Buffers: shared hit=4
Planning Time: 0.160 ms
Execution Time: 2.577 ms
```

## mov_lista_cliente — Movimentações, 1ª página, irrestrito + client_id

mov_lista_cliente                  mediana     0.29 ms (mín 0.28, máx 0.33) · planejamento 0.30 ms ·     57 buffers · Limit → Incremental Sort → Index Scan financial_movements_occurred_idx → Seq Scan companies → Seq Scan financial_accounts

```
Limit  (cost=1.48..57.19 rows=51 width=503) (actual time=0.133..0.186 rows=51 loops=1)
  Buffers: shared hit=57
  ->  Incremental Sort  (cost=1.48..16392.79 rows=15004 width=503) (actual time=0.132..0.183 rows=51 loops=1)
        Sort Key: m.occurred_at DESC, (COALESCE(m.source_sequence, '0'::bigint)) DESC, m.id DESC
        Presorted Key: m.occurred_at
        Full-sort Groups: 2  Sort Method: quicksort  Average Memory: 41kB  Peak Memory: 41kB
        Buffers: shared hit=57
        ->  Nested Loop Left Join  (cost=0.42..15717.61 rows=15004 width=503) (actual time=0.048..0.140 rows=52 loops=1)
              Join Filter: (fa.id = m.financial_account_id)
              Buffers: shared hit=57
              ->  Nested Loop  (cost=0.42..15041.26 rows=15004 width=381) (actual time=0.037..0.106 rows=52 loops=1)
                    Join Filter: (co.id = m.company_id)
                    Buffers: shared hit=56
                    ->  Index Scan using financial_movements_occurred_idx on financial_movements m  (cost=0.42..14214.86 rows=30008 width=358) (actual time=0.028..0.085 rows=52 loops=1)
                          Index Cond: (client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid)
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
                          Buffers: shared hit=55
                    ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.000..0.000 rows=1 loops=52)
                          Buffers: shared hit=1
                          ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.006..0.006 rows=1 loops=1)
                                Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, tru …
                                Buffers: shared hit=1
              ->  Materialize  (cost=0.00..1.18 rows=2 width=37) (actual time=0.000..0.000 rows=1 loops=52)
                    Buffers: shared hit=1
                    ->  Seq Scan on financial_accounts fa  (cost=0.00..1.17 rows=2 width=37) (actual time=0.006..0.006 rows=1 loops=1)
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
                          Buffers: shared hit=1
Planning Time: 0.320 ms
Execution Time: 0.314 ms
```

## mov_lista_cliente_cursor — Movimentações, página profunda por cursor, irrestrito + client_id

mov_lista_cliente_cursor           mediana    15.74 ms (mín 15.71, máx 16.57) · planejamento 0.38 ms ·  30459 buffers · Limit → Incremental Sort → Index Scan financial_movements_occurred_idx → Seq Scan companies → Seq Scan financial_account …

```
Limit  (cost=2.50..110.53 rows=51 width=503) (actual time=15.921..15.927 rows=51 loops=1)
  Buffers: shared hit=30459
  ->  Incremental Sort  (cost=2.50..15744.94 rows=7432 width=503) (actual time=15.920..15.923 rows=51 loops=1)
        Sort Key: m.occurred_at DESC, (COALESCE(m.source_sequence, '0'::bigint)) DESC, m.id DESC
        Presorted Key: m.occurred_at
        Full-sort Groups: 1  Sort Method: quicksort  Average Memory: 58kB  Peak Memory: 58kB
        Pre-sorted Groups: 1  Sort Method: quicksort  Average Memory: 66kB  Peak Memory: 66kB
        Buffers: shared hit=30459
        ->  Nested Loop Left Join  (cost=0.42..15410.50 rows=7432 width=503) (actual time=15.577..15.695 rows=83 loops=1)
              Join Filter: (fa.id = m.financial_account_id)
              Buffers: shared hit=30459
              ->  Nested Loop  (cost=0.42..15074.89 rows=7432 width=381) (actual time=15.551..15.633 rows=83 loops=1)
                    Join Filter: (co.id = m.company_id)
                    Buffers: shared hit=30458
                    ->  Index Scan using financial_movements_occurred_idx on financial_movements m  (cost=0.42..14664.98 rows=14863 width=358) (actual time=15.511..15.575 rows=83 loops=1)
                          Index Cond: (client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid)
                          Filter: (CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), ' …
                          Rows Removed by Filter: 30070
                          Buffers: shared hit=30457
                    ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.000..0.000 rows=1 loops=83)
                          Buffers: shared hit=1
                          ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.017..0.018 rows=1 loops=1)
                                Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, tru …
                                Buffers: shared hit=1
              ->  Materialize  (cost=0.00..1.18 rows=2 width=37) (actual time=0.000..0.000 rows=1 loops=83)
                    Buffers: shared hit=1
                    ->  Seq Scan on financial_accounts fa  (cost=0.00..1.17 rows=2 width=37) (actual time=0.006..0.006 rows=1 loops=1)
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
                          Buffers: shared hit=1
Planning Time: 0.345 ms
Execution Time: 16.121 ms
```

## mov_lista_restrito — Movimentações, 1ª página, carteira restrita sem filtro (só RLS)

mov_lista_restrito                 mediana     0.28 ms (mín 0.27, máx 0.33) · planejamento 0.26 ms ·     56 buffers · Limit → Index Scan financial_movements_listing_idx → Seq Scan companies → Seq Scan financial_accounts

```
Limit  (cost=0.42..53.48 rows=51 width=503) (actual time=0.050..0.169 rows=51 loops=1)
  Buffers: shared hit=56
  ->  Nested Loop Left Join  (cost=0.42..19508.23 rows=18750 width=503) (actual time=0.050..0.165 rows=51 loops=1)
        Join Filter: (fa.id = m.financial_account_id)
        Buffers: shared hit=56
        ->  Nested Loop  (cost=0.42..18663.31 rows=18750 width=381) (actual time=0.041..0.135 rows=51 loops=1)
              Join Filter: (co.id = m.company_id)
              Buffers: shared hit=55
              ->  Index Scan using financial_movements_listing_idx on financial_movements m  (cost=0.42..17630.89 rows=37500 width=358) (actual time=0.030..0.113 rows=51 loops=1)
                    Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text …
                    Buffers: shared hit=54
              ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.000..0.000 rows=1 loops=51)
                    Buffers: shared hit=1
                    ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.007..0.007 rows=1 loops=1)
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
                          Buffers: shared hit=1
        ->  Materialize  (cost=0.00..1.18 rows=2 width=37) (actual time=0.000..0.000 rows=1 loops=51)
              Buffers: shared hit=1
              ->  Seq Scan on financial_accounts fa  (cost=0.00..1.17 rows=2 width=37) (actual time=0.004..0.004 rows=1 loops=1)
                    Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text …
                    Buffers: shared hit=1
Planning Time: 0.291 ms
Execution Time: 0.302 ms
```

## mov_lista_conta — Movimentações de uma conta, 1ª página

mov_lista_conta                    mediana     0.34 ms (mín 0.32, máx 0.43) · planejamento 0.32 ms ·     57 buffers · Limit → Incremental Sort → Index Scan financial_movements_account_idx → Seq Scan companies → Seq Scan financial_accounts

```
Limit  (cost=1.63..65.32 rows=51 width=503) (actual time=0.171..0.221 rows=51 loops=1)
  Buffers: shared hit=57
  ->  Incremental Sort  (cost=1.63..14995.82 rows=12006 width=503) (actual time=0.171..0.218 rows=51 loops=1)
        Sort Key: m.occurred_at DESC, (COALESCE(m.source_sequence, '0'::bigint)) DESC, m.id DESC
        Presorted Key: m.occurred_at
        Full-sort Groups: 2  Sort Method: quicksort  Average Memory: 41kB  Peak Memory: 41kB
        Buffers: shared hit=57
        ->  Nested Loop Left Join  (cost=0.42..14455.55 rows=12006 width=503) (actual time=0.057..0.158 rows=52 loops=1)
              Buffers: shared hit=57
              ->  Nested Loop  (cost=0.42..14094.18 rows=12006 width=381) (actual time=0.047..0.127 rows=52 loops=1)
                    Join Filter: (co.id = m.company_id)
                    Buffers: shared hit=56
                    ->  Index Scan using financial_movements_account_idx on financial_movements m  (cost=0.42..13432.68 rows=24012 width=358) (actual time=0.034..0.103 rows=52 loops=1)
                          Index Cond: ((client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND (financial_account_id = 'e8cd6e7e-1929-4364-aca0-68b7b20773a4'::uuid))
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
                          Buffers: shared hit=55
                    ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.000..0.000 rows=1 loops=52)
                          Buffers: shared hit=1
                          ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.010..0.010 rows=1 loops=1)
                                Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, tru …
                                Buffers: shared hit=1
              ->  Materialize  (cost=0.00..1.18 rows=1 width=37) (actual time=0.000..0.000 rows=1 loops=52)
                    Buffers: shared hit=1
                    ->  Seq Scan on financial_accounts fa  (cost=0.00..1.18 rows=1 width=37) (actual time=0.004..0.005 rows=1 loops=1)
                          Filter: ((id = 'e8cd6e7e-1929-4364-aca0-68b7b20773a4'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COA …
                          Buffers: shared hit=1
Planning Time: 0.367 ms
Execution Time: 0.365 ms
```

## mov_resumo_cliente — Resumo de movimentações por moeda e sentido, cliente inteiro

mov_resumo_cliente                 mediana    31.83 ms (mín 30.19, máx 40.22) · planejamento 0.25 ms ·   2883 buffers · Sort → Aggregate → Seq Scan financial_movements

```
Sort  (cost=6558.26..6558.27 rows=4 width=83) (actual time=35.691..35.692 rows=3 loops=1)
  Sort Key: currency, direction
  Sort Method: quicksort  Memory: 25kB
  Buffers: shared hit=2883
  ->  HashAggregate  (cost=6558.12..6558.22 rows=4 width=83) (actual time=35.661..35.663 rows=3 loops=1)
        Group Key: currency, direction
        Batches: 1  Memory Usage: 24kB
        Buffers: shared hit=2883
        ->  Seq Scan on financial_movements m  (cost=0.00..6258.05 rows=30008 width=17) (actual time=0.017..23.931 rows=60000 loops=1)
              Filter: ((client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE …
              Rows Removed by Filter: 15000
              Buffers: shared hit=2883
Planning:
  Buffers: shared hit=5
Planning Time: 0.270 ms
Execution Time: 35.768 ms
```

## conc_fila_revisao — Fila de revisão da conciliação (pendentes vigentes), 1ª página

conc_fila_revisao                  mediana     0.43 ms (mín 0.40, máx 0.46) · planejamento 0.69 ms ·     71 buffers · Limit → Index Scan reconciliation_items_review_idx → Seq Scan clients → Seq Scan users → Seq Scan users → Seq Scan users → …

```
Limit  (cost=0.28..130.11 rows=51 width=150) (actual time=0.093..0.316 rows=51 loops=1)
  Buffers: shared hit=71
  ->  Nested Loop Left Join  (cost=0.28..3818.84 rows=1500 width=150) (actual time=0.092..0.311 rows=51 loops=1)
        Join Filter: (cu.id = i.created_by)
        Rows Removed by Join Filter: 255
        Buffers: shared hit=71
        ->  Nested Loop Left Join  (cost=0.28..2186.53 rows=1500 width=145) (actual time=0.066..0.189 rows=51 loops=1)
              Join Filter: (eu.id = i.ended_by)
              Rows Removed by Join Filter: 255
              Buffers: shared hit=19
              ->  Nested Loop Left Join  (cost=0.28..2072.96 rows=1500 width=148) (actual time=0.058..0.147 rows=51 loops=1)
                    Join Filter: (ru.id = i.reviewed_by)
                    Rows Removed by Join Filter: 255
                    Buffers: shared hit=18
                    ->  Nested Loop  (cost=0.28..1959.40 rows=1500 width=151) (actual time=0.051..0.105 rows=51 loops=1)
                          Buffers: shared hit=17
                          ->  Index Scan using reconciliation_items_review_idx on reconciliation_items i  (cost=0.28..1939.47 rows=1500 width=128) (actual time=0.036..0.068 rows=51 loops=1)
                                Index Cond: (client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid)
                                Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, tru …
                                Buffers: shared hit=16
                          ->  Materialize  (cost=0.00..1.18 rows=1 width=39) (actual time=0.000..0.000 rows=1 loops=51)
                                Buffers: shared hit=1
                                ->  Seq Scan on clients c  (cost=0.00..1.18 rows=1 width=39) (actual time=0.011..0.012 rows=1 loops=1)
                                      Filter: ((id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (id IS NULL) THEN false WHEN …
                                      Rows Removed by Filter: 3
                                      Buffers: shared hit=1
                    ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.000..0.000 rows=5 loops=51)
                          Buffers: shared hit=1
                          ->  Seq Scan on users ru  (cost=0.00..1.05 rows=5 width=29) (actual time=0.003..0.004 rows=5 loops=1)
                                Buffers: shared hit=1
              ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.000..0.000 rows=5 loops=51)
                    Buffers: shared hit=1
                    ->  Seq Scan on users eu  (cost=0.00..1.05 rows=5 width=29) (actual time=0.004..0.005 rows=5 loops=1)
                          Buffers: shared hit=1
        ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.000..0.001 rows=5 loops=51)
              Buffers: shared hit=1
              ->  Seq Scan on users cu  (cost=0.00..1.05 rows=5 width=29) (actual time=0.001..0.002 rows=5 loops=1)
                    Buffers: shared hit=1
        SubPlan 1
          ->  Aggregate  (cost=1.00..1.01 rows=1 width=8) (actual time=0.001..0.001 rows=1 loops=51)
                Buffers: shared hit=51
                ->  Seq Scan on reconciliation_candidates k  (cost=0.00..1.00 rows=1 width=0) (actual time=0.000..0.000 rows=0 loops=51)
                      Filter: ((item_id = i.id) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope …
                      Buffers: shared hit=51
Planning Time: 0.702 ms
Execution Time: 0.526 ms
```

## conc_fila_revisao_restrito — Fila de revisão, carteira restrita sem filtro de cliente

conc_fila_revisao_restrito         mediana     0.51 ms (mín 0.49, máx 0.83) · planejamento 1.05 ms ·     73 buffers · Limit → Index Scan reconciliation_items_listing_idx → Seq Scan clients → Seq Scan users → Seq Scan users → Seq Scan users  …

```
Limit  (cost=0.41..542.27 rows=51 width=150) (actual time=0.095..0.335 rows=51 loops=1)
  Buffers: shared hit=73
  ->  Nested Loop Left Join  (cost=0.41..7968.89 rows=750 width=150) (actual time=0.094..0.330 rows=51 loops=1)
        Join Filter: (cu.id = i.created_by)
        Rows Removed by Join Filter: 255
        Buffers: shared hit=73
        ->  Nested Loop Left Join  (cost=0.41..7152.21 rows=750 width=145) (actual time=0.075..0.226 rows=51 loops=1)
              Join Filter: (eu.id = i.ended_by)
              Rows Removed by Join Filter: 255
              Buffers: shared hit=21
              ->  Nested Loop Left Join  (cost=0.41..7094.89 rows=750 width=148) (actual time=0.065..0.190 rows=51 loops=1)
                    Join Filter: (ru.id = i.reviewed_by)
                    Rows Removed by Join Filter: 255
                    Buffers: shared hit=20
                    ->  Nested Loop  (cost=0.41..7037.58 rows=750 width=151) (actual time=0.053..0.152 rows=51 loops=1)
                          Join Filter: (c.id = i.client_id)
                          Buffers: shared hit=19
                          ->  Index Scan using reconciliation_items_listing_idx on reconciliation_items i  (cost=0.41..6995.16 rows=1500 width=128) (actual time=0.032..0.118 rows=51 loops=1)
                                Filter: (active AND (review_state = 'pending'::text) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALE …
                                Rows Removed by Filter: 50
                                Buffers: shared hit=18
                          ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.000..0.000 rows=1 loops=51)
                                Buffers: shared hit=1
                                ->  Seq Scan on clients c  (cost=0.00..1.17 rows=2 width=39) (actual time=0.010..0.010 rows=1 loops=1)
                                      Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true …
                                      Buffers: shared hit=1
                    ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.000..0.000 rows=5 loops=51)
                          Buffers: shared hit=1
                          ->  Seq Scan on users ru  (cost=0.00..1.05 rows=5 width=29) (actual time=0.004..0.005 rows=5 loops=1)
                                Buffers: shared hit=1
              ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.000..0.000 rows=5 loops=51)
                    Buffers: shared hit=1
                    ->  Seq Scan on users eu  (cost=0.00..1.05 rows=5 width=29) (actual time=0.004..0.005 rows=5 loops=1)
                          Buffers: shared hit=1
        ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.000..0.000 rows=5 loops=51)
              Buffers: shared hit=1
              ->  Seq Scan on users cu  (cost=0.00..1.05 rows=5 width=29) (actual time=0.001..0.002 rows=5 loops=1)
                    Buffers: shared hit=1
        SubPlan 1
          ->  Aggregate  (cost=1.00..1.01 rows=1 width=8) (actual time=0.001..0.001 rows=1 loops=51)
                Buffers: shared hit=51
                ->  Seq Scan on reconciliation_candidates k  (cost=0.00..1.00 rows=1 width=0) (actual time=0.000..0.000 rows=0 loops=51)
                      Filter: ((item_id = i.id) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope …
                      Buffers: shared hit=51
Planning:
  Buffers: shared hit=3
Planning Time: 0.902 ms
Execution Time: 0.539 ms
```

## conc_itens_execucao — Resultados de uma execução de conciliação, 1ª página

conc_itens_execucao                mediana     0.53 ms (mín 0.46, máx 0.72) · planejamento 0.78 ms ·     65 buffers · Limit → Index Scan reconciliation_items_listing_idx → Seq Scan clients → Seq Scan users → Seq Scan users → Seq Scan users  …

```
Limit  (cost=0.41..184.42 rows=51 width=150) (actual time=0.091..0.276 rows=51 loops=1)
  Buffers: shared hit=65
  ->  Nested Loop Left Join  (cost=0.41..10824.53 rows=3000 width=150) (actual time=0.089..0.270 rows=51 loops=1)
        Join Filter: (cu.id = i.created_by)
        Rows Removed by Join Filter: 255
        Buffers: shared hit=65
        ->  Nested Loop Left Join  (cost=0.41..7560.96 rows=3000 width=145) (actual time=0.075..0.174 rows=51 loops=1)
              Join Filter: (eu.id = i.ended_by)
              Rows Removed by Join Filter: 255
              Buffers: shared hit=13
              ->  Nested Loop Left Join  (cost=0.41..7334.90 rows=3000 width=148) (actual time=0.064..0.136 rows=51 loops=1)
                    Join Filter: (ru.id = i.reviewed_by)
                    Rows Removed by Join Filter: 255
                    Buffers: shared hit=12
                    ->  Nested Loop  (cost=0.41..7108.84 rows=3000 width=151) (actual time=0.051..0.097 rows=51 loops=1)
                          Buffers: shared hit=11
                          ->  Index Scan using reconciliation_items_listing_idx on reconciliation_items i  (cost=0.41..7070.16 rows=3000 width=128) (actual time=0.032..0.060 rows=51 loops=1)
                                Filter: ((client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND (run_id = 'a83cfb34-b8e0-8952-9175-2858cdf64204'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::tex …
                                Buffers: shared hit=10
                          ->  Materialize  (cost=0.00..1.18 rows=1 width=39) (actual time=0.000..0.000 rows=1 loops=51)
                                Buffers: shared hit=1
                                ->  Seq Scan on clients c  (cost=0.00..1.18 rows=1 width=39) (actual time=0.010..0.011 rows=1 loops=1)
                                      Filter: ((id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (id IS NULL) THEN false WHEN …
                                      Rows Removed by Filter: 3
                                      Buffers: shared hit=1
                    ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.000..0.000 rows=5 loops=51)
                          Buffers: shared hit=1
                          ->  Seq Scan on users ru  (cost=0.00..1.05 rows=5 width=29) (actual time=0.003..0.004 rows=5 loops=1)
                                Buffers: shared hit=1
              ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.000..0.000 rows=5 loops=51)
                    Buffers: shared hit=1
                    ->  Seq Scan on users eu  (cost=0.00..1.05 rows=5 width=29) (actual time=0.001..0.002 rows=5 loops=1)
                          Buffers: shared hit=1
        ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.000..0.000 rows=5 loops=51)
              Buffers: shared hit=1
              ->  Seq Scan on users cu  (cost=0.00..1.05 rows=5 width=29) (actual time=0.004..0.004 rows=5 loops=1)
                    Buffers: shared hit=1
        SubPlan 1
          ->  Aggregate  (cost=1.00..1.01 rows=1 width=8) (actual time=0.001..0.001 rows=1 loops=51)
                Buffers: shared hit=51
                ->  Seq Scan on reconciliation_candidates k  (cost=0.00..1.00 rows=1 width=0) (actual time=0.000..0.000 rows=0 loops=51)
                      Filter: ((item_id = i.id) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope …
                      Buffers: shared hit=51
Planning Time: 0.782 ms
Execution Time: 0.437 ms
```

## conc_membros_pagina — Membros (transações) dos 50 resultados de uma página

conc_membros_pagina                mediana     0.47 ms (mín 0.43, máx 0.65) · planejamento 0.54 ms ·    289 buffers · Sort → Bitmap Heap Scan reconciliation_item_members → Bitmap Index Scan reconciliation_item_members_item_transaction_uniqu …

```
Sort  (cost=787.41..787.44 rows=12 width=124) (actual time=0.338..0.341 rows=50 loops=1)
  Sort Key: x.item_id, x."position", x.id
  Sort Method: quicksort  Memory: 30kB
  Buffers: shared hit=289
  ->  Nested Loop  (cost=207.30..787.19 rows=12 width=124) (actual time=0.144..0.290 rows=50 loops=1)
        Buffers: shared hit=289
        ->  Bitmap Heap Scan on reconciliation_item_members x  (cost=206.89..367.70 rows=50 width=57) (actual time=0.120..0.131 rows=50 loops=1)
              Recheck Cond: ((item_id = ANY ('{928c3966-4a17-69b2-60c0-d8a38f83e4d6,afe4b952-f6e8-93ff-e109-7f56edaa498f,d0f93679-f6de-2b28-4762-8c44e8262038,b3aae57c-e2aa-91c2-8830-224341b44a32,abe37bfa-4ba9-2743-2654-04ae1e9003f1,1457ec30 …
              Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = '' …
              Heap Blocks: exact=2
              Buffers: shared hit=89
              ->  Bitmap Index Scan on reconciliation_item_members_item_transaction_unique  (cost=0.00..206.75 rows=49 width=0) (actual time=0.103..0.104 rows=50 loops=1)
                    Index Cond: (item_id = ANY ('{928c3966-4a17-69b2-60c0-d8a38f83e4d6,afe4b952-f6e8-93ff-e109-7f56edaa498f,d0f93679-f6de-2b28-4762-8c44e8262038,b3aae57c-e2aa-91c2-8830-224341b44a32,abe37bfa-4ba9-2743-2654-04ae1e9003f1,1457e …
                    Buffers: shared hit=87
        ->  Index Scan using transactions_id_client_unique on transactions t  (cost=0.42..8.39 rows=1 width=30) (actual time=0.003..0.003 rows=1 loops=50)
              Index Cond: (id = x.transaction_id)
              Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = '' …
              Buffers: shared hit=200
Planning:
  Buffers: shared hit=8
Planning Time: 0.371 ms
Execution Time: 0.420 ms
```

## aud_achados_cliente — Achados de auditoria vigentes, 1ª página

aud_achados_cliente                mediana     0.64 ms (mín 0.55, máx 0.82) · planejamento 6.58 ms ·     14 buffers · Limit → Index Scan audit_findings_listing_idx → Seq Scan companies → Index Scan audits_id_client_unique → Seq Scan clients …

```
Limit  (cost=0.41..70.10 rows=51 width=253) (actual time=0.188..0.351 rows=51 loops=1)
  Buffers: shared hit=14
  ->  Nested Loop Left Join  (cost=0.41..5125.01 rows=3750 width=253) (actual time=0.186..0.346 rows=51 loops=1)
        Join Filter: (df.audit_finding_id = f.id)
        Buffers: shared hit=14
        ->  Nested Loop Left Join  (cost=0.41..5047.99 rows=3750 width=210) (actual time=0.172..0.319 rows=51 loops=1)
              Join Filter: (ap.id = f.approved_by)
              Rows Removed by Join Filter: 255
              Buffers: shared hit=13
              ->  Nested Loop Left Join  (cost=0.41..4765.68 rows=3750 width=213) (actual time=0.165..0.285 rows=51 loops=1)
                    Join Filter: (rv.id = f.reviewed_by)
                    Rows Removed by Join Filter: 255
                    Buffers: shared hit=12
                    ->  Nested Loop Left Join  (cost=0.41..4483.37 rows=3750 width=216) (actual time=0.149..0.243 rows=51 loops=1)
                          Join Filter: (d.id = f.reference_document_id)
                          Buffers: shared hit=11
                          ->  Nested Loop Left Join  (cost=0.41..4426.11 rows=3750 width=216) (actual time=0.133..0.217 rows=51 loops=1)
                                Join Filter: (fa.id = f.financial_account_id)
                                Buffers: shared hit=10
                                ->  Nested Loop  (cost=0.41..4321.82 rows=3750 width=211) (actual time=0.125..0.199 rows=51 loops=1)
                                      Buffers: shared hit=9
                                      ->  Nested Loop  (cost=0.41..4273.76 rows=3750 width=188) (actual time=0.114..0.175 rows=51 loops=1)
                                            Join Filter: (a.id = f.audit_id)
                                            Buffers: shared hit=8
                                            ->  Nested Loop  (cost=0.29..4209.33 rows=3750 width=186) (actual time=0.075..0.126 rows=51 loops=1)
                                                  Join Filter: (co.id = f.company_id)
                                                  Buffers: shared hit=6
                                                  ->  Index Scan using audit_findings_listing_idx on audit_findings f  (cost=0.29..4001.91 rows=7500 width=179) (actual time=0.046..0.066 rows=51 loops=1)
                                                        Index Cond: (client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid)
                                                        Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app. …
                                                        Buffers: shared hit=5
                                                  ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.001..0.001 rows=1 loops=51)
                                                        Buffers: shared hit=1
                                                        ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.023..0.023 rows=1 loops=1)
                                                              Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting …
                                                              Buffers: shared hit=1
                                            ->  Materialize  (cost=0.12..8.18 rows=1 width=34) (actual time=0.001..0.001 rows=1 loops=51)
                                                  Buffers: shared hit=2
                                                  ->  Index Scan using audits_id_client_unique on audits a  (cost=0.12..8.17 rows=1 width=34) (actual time=0.036..0.037 rows=1 loops=1)
                                                        Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app. …
                                                        Buffers: shared hit=2
                                      ->  Materialize  (cost=0.00..1.18 rows=1 width=39) (actual time=0.000..0.000 rows=1 loops=51)
                                            Buffers: shared hit=1
                                            ->  Seq Scan on clients c  (cost=0.00..1.18 rows=1 width=39) (actual time=0.010..0.011 rows=1 loops=1)
                                                  Filter: ((id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (id IS NULL) THE …
                                                  Rows Removed by Filter: 3
                                                  Buffers: shared hit=1
                                ->  Materialize  (cost=0.00..1.18 rows=2 width=37) (actual time=0.000..0.000 rows=1 loops=51)
                                      Buffers: shared hit=1
                                      ->  Seq Scan on financial_accounts fa  (cost=0.00..1.17 rows=2 width=37) (actual time=0.005..0.005 rows=1 loops=1)
                                            Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope …
                                            Buffers: shared hit=1
                          ->  Materialize  (cost=0.00..1.00 rows=1 width=16) (actual time=0.000..0.000 rows=0 loops=51)
                                Buffers: shared hit=1
                                ->  Seq Scan on documents d  (cost=0.00..1.00 rows=1 width=16) (actual time=0.004..0.004 rows=0 loops=1)
                                      Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::tex …
                                      Buffers: shared hit=1
                    ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.000..0.000 rows=5 loops=51)
                          Buffers: shared hit=1
                          ->  Seq Scan on users rv  (cost=0.00..1.05 rows=5 width=29) (actual time=0.004..0.004 rows=5 loops=1)
                                Buffers: shared hit=1
              ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.000..0.000 rows=5 loops=51)
                    Buffers: shared hit=1
                    ->  Seq Scan on users ap  (cost=0.00..1.05 rows=5 width=29) (actual time=0.001..0.001 rows=5 loops=1)
                          Buffers: shared hit=1
        ->  Materialize  (cost=0.00..2.02 rows=1 width=32) (actual time=0.000..0.000 rows=0 loops=51)
              Buffers: shared hit=1
              ->  Nested Loop Left Join  (cost=0.00..2.01 rows=1 width=32) (actual time=0.006..0.007 rows=0 loops=1)
                    Join Filter: (dp.id = df.dispute_id)
                    Buffers: shared hit=1
                    ->  Seq Scan on dispute_findings df  (cost=0.00..1.00 rows=1 width=32) (actual time=0.006..0.006 rows=0 loops=1)
                          Filter: (active AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::tex …
                          Buffers: shared hit=1
                    ->  Seq Scan on disputes dp  (cost=0.00..1.00 rows=1 width=16) (never executed)
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
Planning:
  Buffers: shared hit=10
Planning Time: 7.428 ms
Execution Time: 0.656 ms
```

## aud_achados_pendentes — Achados pendentes de revisão de uma auditoria

aud_achados_pendentes              mediana     0.63 ms (mín 0.61, máx 0.75) · planejamento 7.29 ms ·     14 buffers · Limit → Index Scan audit_findings_listing_idx → Seq Scan companies → Index Scan audits_client_idx → Seq Scan clients → Seq …

```
Limit  (cost=0.41..70.74 rows=51 width=253) (actual time=0.159..0.315 rows=51 loops=1)
  Buffers: shared hit=14
  ->  Nested Loop Left Join  (cost=0.41..5171.88 rows=3750 width=253) (actual time=0.158..0.310 rows=51 loops=1)
        Join Filter: (df.audit_finding_id = f.id)
        Buffers: shared hit=14
        ->  Nested Loop Left Join  (cost=0.41..5094.87 rows=3750 width=210) (actual time=0.143..0.284 rows=51 loops=1)
              Join Filter: (ap.id = f.approved_by)
              Rows Removed by Join Filter: 255
              Buffers: shared hit=13
              ->  Nested Loop Left Join  (cost=0.41..4812.56 rows=3750 width=213) (actual time=0.132..0.246 rows=51 loops=1)
                    Join Filter: (rv.id = f.reviewed_by)
                    Rows Removed by Join Filter: 255
                    Buffers: shared hit=12
                    ->  Nested Loop Left Join  (cost=0.41..4530.24 rows=3750 width=216) (actual time=0.123..0.211 rows=51 loops=1)
                          Join Filter: (d.id = f.reference_document_id)
                          Buffers: shared hit=11
                          ->  Nested Loop Left Join  (cost=0.41..4472.99 rows=3750 width=216) (actual time=0.110..0.189 rows=51 loops=1)
                                Join Filter: (fa.id = f.financial_account_id)
                                Buffers: shared hit=10
                                ->  Nested Loop  (cost=0.41..4368.70 rows=3750 width=211) (actual time=0.102..0.171 rows=51 loops=1)
                                      Buffers: shared hit=9
                                      ->  Nested Loop  (cost=0.41..4320.64 rows=3750 width=188) (actual time=0.087..0.144 rows=51 loops=1)
                                            Buffers: shared hit=8
                                            ->  Nested Loop  (cost=0.29..4265.58 rows=3750 width=186) (actual time=0.058..0.103 rows=51 loops=1)
                                                  Join Filter: (co.id = f.company_id)
                                                  Buffers: shared hit=6
                                                  ->  Index Scan using audit_findings_listing_idx on audit_findings f  (cost=0.29..4058.16 rows=7500 width=179) (actual time=0.036..0.069 rows=51 loops=1)
                                                        Index Cond: (client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid)
                                                        Filter: ((status = ANY ('{pending_review}'::text[])) AND (audit_id = '074f4cde-29bc-6f1c-1184-5d8745d7cca7'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, tru …
                                                        Buffers: shared hit=5
                                                  ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.000..0.000 rows=1 loops=51)
                                                        Buffers: shared hit=1
                                                        ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.013..0.013 rows=1 loops=1)
                                                              Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting …
                                                              Buffers: shared hit=1
                                            ->  Materialize  (cost=0.12..8.18 rows=1 width=34) (actual time=0.001..0.001 rows=1 loops=51)
                                                  Buffers: shared hit=2
                                                  ->  Index Scan using audits_client_idx on audits a  (cost=0.12..8.18 rows=1 width=34) (actual time=0.021..0.022 rows=1 loops=1)
                                                        Index Cond: (id = '074f4cde-29bc-6f1c-1184-5d8745d7cca7'::uuid)
                                                        Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app. …
                                                        Buffers: shared hit=2
                                      ->  Materialize  (cost=0.00..1.18 rows=1 width=39) (actual time=0.000..0.000 rows=1 loops=51)
                                            Buffers: shared hit=1
                                            ->  Seq Scan on clients c  (cost=0.00..1.18 rows=1 width=39) (actual time=0.009..0.009 rows=1 loops=1)
                                                  Filter: ((id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (id IS NULL) THE …
                                                  Rows Removed by Filter: 3
                                                  Buffers: shared hit=1
                                ->  Materialize  (cost=0.00..1.18 rows=2 width=37) (actual time=0.000..0.000 rows=1 loops=51)
                                      Buffers: shared hit=1
                                      ->  Seq Scan on financial_accounts fa  (cost=0.00..1.17 rows=2 width=37) (actual time=0.005..0.005 rows=1 loops=1)
                                            Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope …
                                            Buffers: shared hit=1
                          ->  Materialize  (cost=0.00..1.00 rows=1 width=16) (actual time=0.000..0.000 rows=0 loops=51)
                                Buffers: shared hit=1
                                ->  Seq Scan on documents d  (cost=0.00..1.00 rows=1 width=16) (actual time=0.006..0.007 rows=0 loops=1)
                                      Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::tex …
                                      Buffers: shared hit=1
                    ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.000..0.000 rows=5 loops=51)
                          Buffers: shared hit=1
                          ->  Seq Scan on users rv  (cost=0.00..1.05 rows=5 width=29) (actual time=0.003..0.004 rows=5 loops=1)
                                Buffers: shared hit=1
              ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.000..0.000 rows=5 loops=51)
                    Buffers: shared hit=1
                    ->  Seq Scan on users ap  (cost=0.00..1.05 rows=5 width=29) (actual time=0.004..0.004 rows=5 loops=1)
                          Buffers: shared hit=1
        ->  Materialize  (cost=0.00..2.02 rows=1 width=32) (actual time=0.000..0.000 rows=0 loops=51)
              Buffers: shared hit=1
              ->  Nested Loop Left Join  (cost=0.00..2.01 rows=1 width=32) (actual time=0.004..0.004 rows=0 loops=1)
                    Join Filter: (dp.id = df.dispute_id)
                    Buffers: shared hit=1
                    ->  Seq Scan on dispute_findings df  (cost=0.00..1.00 rows=1 width=32) (actual time=0.003..0.003 rows=0 loops=1)
                          Filter: (active AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::tex …
                          Buffers: shared hit=1
                    ->  Seq Scan on disputes dp  (cost=0.00..1.00 rows=1 width=16) (never executed)
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '' …
Planning:
  Buffers: shared hit=10
Planning Time: 5.306 ms
Execution Time: 0.613 ms
```

## aud_achados_restrito — Achados de auditoria vigentes, carteira restrita sem filtro (só RLS)

aud_achados_restrito               mediana    38.21 ms (mín 37.23, máx 41.14) · planejamento 6.82 ms ·    899 buffers · Limit → Sort → Seq Scan audits → Seq Scan audit_findings → Seq Scan clients → Seq Scan companies → Seq Scan financial_ac …

```
Limit  (cost=1726.53..1726.66 rows=51 width=253) (actual time=41.615..41.628 rows=51 loops=1)
  Buffers: shared hit=899
  ->  Sort  (cost=1726.53..1731.22 rows=1875 width=253) (actual time=41.613..41.623 rows=51 loops=1)
        Sort Key: f.created_at DESC, f.id DESC
        Sort Method: top-N heapsort  Memory: 38kB
        Buffers: shared hit=899
        ->  Hash Left Join  (cost=8.85..1663.97 rows=1875 width=253) (actual time=0.165..36.724 rows=15000 loops=1)
              Hash Cond: (f.id = df.audit_finding_id)
              Buffers: shared hit=899
              ->  Hash Left Join  (cost=6.82..1645.53 rows=1875 width=210) (actual time=0.152..33.322 rows=15000 loops=1)
                    Hash Cond: (f.approved_by = ap.id)
                    Buffers: shared hit=898
                    ->  Hash Left Join  (cost=5.71..1639.50 rows=1875 width=213) (actual time=0.143..31.335 rows=15000 loops=1)
                          Hash Cond: (f.reviewed_by = rv.id)
                          Buffers: shared hit=897
                          ->  Hash Left Join  (cost=4.60..1633.46 rows=1875 width=216) (actual time=0.127..29.451 rows=15000 loops=1)
                                Hash Cond: (f.reference_document_id = d.id)
                                Buffers: shared hit=896
                                ->  Hash Left Join  (cost=3.58..1627.53 rows=1875 width=216) (actual time=0.121..27.501 rows=15000 loops=1)
                                      Hash Cond: (f.financial_account_id = fa.id)
                                      Buffers: shared hit=895
                                      ->  Nested Loop  (cost=2.39..1616.20 rows=1875 width=211) (actual time=0.101..24.884 rows=15000 loops=1)
                                            Join Filter: (a.id = f.audit_id)
                                            Buffers: shared hit=894
                                            ->  Seq Scan on audits a  (cost=0.00..9.04 rows=1 width=34) (actual time=0.028..0.034 rows=1 loops=1)
                                                  Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client …
                                                  Buffers: shared hit=9
                                            ->  Hash Join  (cost=2.39..1583.72 rows=1875 width=209) (actual time=0.071..22.918 rows=15000 loops=1)
                                                  Hash Cond: (f.company_id = co.id)
                                                  Buffers: shared hit=885
                                                  ->  Hash Join  (cost=1.19..1562.24 rows=3750 width=202) (actual time=0.048..20.296 rows=15000 loops=1)
                                                        Hash Cond: (f.client_id = c.id)
                                                        Buffers: shared hit=884
                                                        ->  Seq Scan on audit_findings f  (cost=0.00..1520.50 rows=7500 width=179) (actual time=0.023..17.087 rows=15000 loops=1)
                                                              Filter: (active AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(cur …
                                                              Buffers: shared hit=883
                                                        ->  Hash  (cost=1.17..1.17 rows=2 width=39) (actual time=0.021..0.021 rows=1 loops=1)
                                                              Buckets: 1024  Batches: 1  Memory Usage: 9kB
                                                              Buffers: shared hit=1
                                                              ->  Seq Scan on clients c  (cost=0.00..1.17 rows=2 width=39) (actual time=0.007..0.009 rows=1 loops=1)
                                                                    Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (id IS NULL) THEN false WHEN (COALESCE(current_setting( …
                                                                    Rows Removed by Filter: 3
                                                                    Buffers: shared hit=1
                                                  ->  Hash  (cost=1.17..1.17 rows=2 width=39) (actual time=0.019..0.019 rows=1 loops=1)
                                                        Buckets: 1024  Batches: 1  Memory Usage: 9kB
                                                        Buffers: shared hit=1
                                                        ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.007..0.009 rows=1 loops=1)
                                                              Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting …
                                                              Rows Removed by Filter: 3
                                                              Buffers: shared hit=1
                                      ->  Hash  (cost=1.17..1.17 rows=2 width=37) (actual time=0.017..0.018 rows=1 loops=1)
                                            Buckets: 1024  Batches: 1  Memory Usage: 9kB
                                            Buffers: shared hit=1
                                            ->  Seq Scan on financial_accounts fa  (cost=0.00..1.17 rows=2 width=37) (actual time=0.010..0.012 rows=1 loops=1)
                                                  Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client …
                                                  Rows Removed by Filter: 3
                                                  Buffers: shared hit=1
                                ->  Hash  (cost=1.00..1.00 rows=1 width=16) (actual time=0.003..0.004 rows=0 loops=1)
                                      Buckets: 1024  Batches: 1  Memory Usage: 8kB
                                      Buffers: shared hit=1
                                      ->  Seq Scan on documents d  (cost=0.00..1.00 rows=1 width=16) (actual time=0.003..0.003 rows=0 loops=1)
                                            Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope …
                                            Buffers: shared hit=1
                          ->  Hash  (cost=1.05..1.05 rows=5 width=29) (actual time=0.013..0.013 rows=5 loops=1)
                                Buckets: 1024  Batches: 1  Memory Usage: 9kB
                                Buffers: shared hit=1
                                ->  Seq Scan on users rv  (cost=0.00..1.05 rows=5 width=29) (actual time=0.006..0.007 rows=5 loops=1)
                                      Buffers: shared hit=1
                    ->  Hash  (cost=1.05..1.05 rows=5 width=29) (actual time=0.007..0.007 rows=5 loops=1)
                          Buckets: 1024  Batches: 1  Memory Usage: 9kB
                          Buffers: shared hit=1
                          ->  Seq Scan on users ap  (cost=0.00..1.05 rows=5 width=29) (actual time=0.001..0.002 rows=5 loops=1)
                                Buffers: shared hit=1
              ->  Hash  (cost=2.01..2.01 rows=1 width=32) (actual time=0.009..0.010 rows=0 loops=1)
                    Buckets: 1024  Batches: 1  Memory Usage: 8kB
                    Buffers: shared hit=1
                    ->  Nested Loop Left Join  (cost=0.00..2.01 rows=1 width=32) (actual time=0.009..0.010 rows=0 loops=1)
                          Join Filter: (dp.id = df.dispute_id)
                          Buffers: shared hit=1
                          ->  Seq Scan on dispute_findings df  (cost=0.00..1.00 rows=1 width=32) (actual time=0.009..0.009 rows=0 loops=1)
                                Filter: (active AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope …
                                Buffers: shared hit=1
                          ->  Seq Scan on disputes dp  (cost=0.00..1.00 rows=1 width=16) (never executed)
                                Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, tru …
Planning:
  Buffers: shared hit=13
Planning Time: 8.595 ms
Execution Time: 41.955 ms
```

## vaz_achados_restrito — Achados de vazamento vigentes, carteira restrita sem filtro (só RLS)

vaz_achados_restrito               mediana    22.54 ms (mín 22.20, máx 24.80) · planejamento 0.53 ms ·    472 buffers · Limit → Sort → Seq Scan leakage_findings → Seq Scan clients → Seq Scan companies → Seq Scan users

```
Limit  (cost=1247.68..1247.81 rows=51 width=157) (actual time=22.157..22.178 rows=51 loops=1)
  Buffers: shared hit=472
  ->  Sort  (cost=1247.68..1252.37 rows=1875 width=157) (actual time=22.156..22.173 rows=51 loops=1)
        Sort Key: f.detected_at DESC, f.id DESC
        Sort Method: top-N heapsort  Memory: 38kB
        Buffers: shared hit=472
        ->  Hash Left Join  (cost=3.50..1185.13 rows=1875 width=157) (actual time=0.093..19.063 rows=15000 loops=1)
              Hash Cond: (f.stage_changed_by = su.id)
              Buffers: shared hit=472
              ->  Hash Join  (cost=2.39..1169.72 rows=1875 width=133) (actual time=0.072..16.696 rows=15000 loops=1)
                    Hash Cond: (f.company_id = co.id)
                    Buffers: shared hit=471
                    ->  Hash Join  (cost=1.19..1148.24 rows=3750 width=126) (actual time=0.043..14.778 rows=15000 loops=1)
                          Hash Cond: (f.client_id = c.id)
                          Buffers: shared hit=470
                          ->  Seq Scan on leakage_findings f  (cost=0.00..1106.50 rows=7500 width=103) (actual time=0.009..12.085 rows=15000 loops=1)
                                Filter: (active AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope …
                                Buffers: shared hit=469
                          ->  Hash  (cost=1.17..1.17 rows=2 width=39) (actual time=0.031..0.032 rows=1 loops=1)
                                Buckets: 1024  Batches: 1  Memory Usage: 9kB
                                Buffers: shared hit=1
                                ->  Seq Scan on clients c  (cost=0.00..1.17 rows=2 width=39) (actual time=0.005..0.008 rows=1 loops=1)
                                      Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true …
                                      Rows Removed by Filter: 3
                                      Buffers: shared hit=1
                    ->  Hash  (cost=1.17..1.17 rows=2 width=39) (actual time=0.025..0.026 rows=1 loops=1)
                          Buckets: 1024  Batches: 1  Memory Usage: 9kB
                          Buffers: shared hit=1
                          ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.015..0.018 rows=1 loops=1)
                                Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, tru …
                                Rows Removed by Filter: 3
                                Buffers: shared hit=1
              ->  Hash  (cost=1.05..1.05 rows=5 width=29) (actual time=0.017..0.017 rows=5 loops=1)
                    Buckets: 1024  Batches: 1  Memory Usage: 9kB
                    Buffers: shared hit=1
                    ->  Seq Scan on users su  (cost=0.00..1.05 rows=5 width=29) (actual time=0.010..0.011 rows=5 loops=1)
                          Buffers: shared hit=1
Planning:
  Buffers: shared hit=9
Planning Time: 0.501 ms
Execution Time: 22.286 ms
```

## vaz_achados_cliente — Achados de vazamento vigentes, 1ª página

vaz_achados_cliente                mediana     0.16 ms (mín 0.15, máx 0.20) · planejamento 0.38 ms ·      7 buffers · Limit → Index Scan leakage_findings_listing_idx → Seq Scan companies → Seq Scan clients → Seq Scan users

```
Limit  (cost=0.29..49.26 rows=51 width=157) (actual time=0.041..0.109 rows=51 loops=1)
  Buffers: shared hit=7
  ->  Nested Loop Left Join  (cost=0.29..3601.08 rows=3750 width=157) (actual time=0.041..0.106 rows=51 loops=1)
        Join Filter: (su.id = f.stage_changed_by)
        Rows Removed by Join Filter: 255
        Buffers: shared hit=7
        ->  Nested Loop  (cost=0.29..3300.02 rows=3750 width=133) (actual time=0.036..0.073 rows=51 loops=1)
              Buffers: shared hit=6
              ->  Nested Loop  (cost=0.29..3251.96 rows=3750 width=110) (actual time=0.031..0.058 rows=51 loops=1)
                    Join Filter: (co.id = f.company_id)
                    Buffers: shared hit=5
                    ->  Index Scan using leakage_findings_listing_idx on leakage_findings f  (cost=0.29..3044.53 rows=7500 width=103) (actual time=0.024..0.042 rows=51 loops=1)
                          Index Cond: (client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid)
                          Filter: (active AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::tex …
                          Buffers: shared hit=4
                    ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.000..0.000 rows=1 loops=51)
                          Buffers: shared hit=1
                          ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.005..0.005 rows=1 loops=1)
                                Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, tru …
                                Buffers: shared hit=1
              ->  Materialize  (cost=0.00..1.18 rows=1 width=39) (actual time=0.000..0.000 rows=1 loops=51)
                    Buffers: shared hit=1
                    ->  Seq Scan on clients c  (cost=0.00..1.18 rows=1 width=39) (actual time=0.004..0.004 rows=1 loops=1)
                          Filter: ((id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (id IS NULL) THEN false WHEN (COALESCE(c …
                          Rows Removed by Filter: 3
                          Buffers: shared hit=1
        ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.000..0.000 rows=5 loops=51)
              Buffers: shared hit=1
              ->  Seq Scan on users su  (cost=0.00..1.05 rows=5 width=29) (actual time=0.002..0.002 rows=5 loops=1)
                    Buffers: shared hit=1
Planning:
  Buffers: shared hit=6
Planning Time: 0.346 ms
Execution Time: 0.148 ms
```

## vaz_achados_estagio — Achados de vazamento validados (drilldown do dashboard)

vaz_achados_estagio                mediana     0.24 ms (mín 0.21, máx 0.26) · planejamento 0.41 ms ·     13 buffers · Limit → Index Scan leakage_findings_listing_idx → Seq Scan companies → Seq Scan clients → Seq Scan users

```
Limit  (cost=0.29..174.53 rows=51 width=157) (actual time=0.066..0.182 rows=51 loops=1)
  Buffers: shared hit=13
  ->  Nested Loop Left Join  (cost=0.29..3205.03 rows=938 width=157) (actual time=0.066..0.179 rows=51 loops=1)
        Join Filter: (su.id = f.stage_changed_by)
        Rows Removed by Join Filter: 255
        Buffers: shared hit=13
        ->  Nested Loop  (cost=0.29..3128.93 rows=938 width=133) (actual time=0.050..0.135 rows=51 loops=1)
              Buffers: shared hit=12
              ->  Nested Loop  (cost=0.29..3116.02 rows=938 width=110) (actual time=0.041..0.115 rows=51 loops=1)
                    Join Filter: (co.id = f.company_id)
                    Buffers: shared hit=11
                    ->  Index Scan using leakage_findings_listing_idx on leakage_findings f  (cost=0.29..3063.28 rows=1875 width=103) (actual time=0.026..0.091 rows=51 loops=1)
                          Index Cond: (client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid)
                          Filter: (active AND (stage = ANY ('{validated}'::text[])) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALES …
                          Rows Removed by Filter: 153
                          Buffers: shared hit=10
                    ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.000..0.000 rows=1 loops=51)
                          Buffers: shared hit=1
                          ->  Seq Scan on companies co  (cost=0.00..1.17 rows=2 width=39) (actual time=0.004..0.005 rows=1 loops=1)
                                Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, tru …
                                Buffers: shared hit=1
              ->  Materialize  (cost=0.00..1.18 rows=1 width=39) (actual time=0.000..0.000 rows=1 loops=51)
                    Buffers: shared hit=1
                    ->  Seq Scan on clients c  (cost=0.00..1.18 rows=1 width=39) (actual time=0.003..0.004 rows=1 loops=1)
                          Filter: ((id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (id IS NULL) THEN false WHEN (COALESCE(c …
                          Rows Removed by Filter: 3
                          Buffers: shared hit=1
        ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.000..0.000 rows=5 loops=51)
              Buffers: shared hit=1
              ->  Seq Scan on users su  (cost=0.00..1.05 rows=5 width=29) (actual time=0.002..0.003 rows=5 loops=1)
                    Buffers: shared hit=1
Planning:
  Buffers: shared hit=6
Planning Time: 0.373 ms
Execution Time: 0.244 ms
```

## staging_pagina — Staging de uma ingestão, 1ª página na ordem do arquivo

staging_pagina                     mediana     0.17 ms (mín 0.14, máx 0.19) · planejamento 0.09 ms ·      4 buffers · Limit → Index Scan staging_records_row_unique

```
Limit  (cost=0.29..21.50 rows=51 width=194) (actual time=0.053..0.123 rows=51 loops=1)
  Buffers: shared hit=4
  ->  Index Scan using staging_records_row_unique on staging_records  (cost=0.29..6240.66 rows=15000 width=194) (actual time=0.052..0.120 rows=51 loops=1)
        Index Cond: (ingestion_id = '797a557d-ade4-ad47-f938-f0a8446f98b2'::uuid)
        Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = ''::text …
        Buffers: shared hit=4
Planning Time: 0.120 ms
Execution Time: 0.161 ms
```

## staging_cursor — Staging de uma ingestão, página profunda por cursor

staging_cursor                     mediana     0.17 ms (mín 0.16, máx 0.17) · planejamento 0.12 ms ·      6 buffers · Limit → Index Scan staging_records_row_unique

```
Limit  (cost=0.29..6.10 rows=1 width=194) (actual time=0.035..0.115 rows=51 loops=1)
  Buffers: shared hit=6
  ->  Index Scan using staging_records_row_unique on staging_records  (cost=0.29..6.10 rows=1 width=194) (actual time=0.034..0.111 rows=51 loops=1)
        Index Cond: ((ingestion_id = '797a557d-ade4-ad47-f938-f0a8446f98b2'::uuid) AND (ROW(table_index, row_number) > ROW(0, 15000)))
        Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = ''::text …
        Buffers: shared hit=6
Planning Time: 0.098 ms
Execution Time: 0.154 ms
```

## staging_invalidas — Staging filtrado por situação (inválidas), página por cursor

staging_invalidas                  mediana     0.24 ms (mín 0.23, máx 0.25) · planejamento 0.10 ms ·     24 buffers · Limit → Index Scan staging_records_row_unique

```
Limit  (cost=0.29..6.11 rows=1 width=194) (actual time=0.039..0.193 rows=51 loops=1)
  Buffers: shared hit=24
  ->  Index Scan using staging_records_row_unique on staging_records  (cost=0.29..6.11 rows=1 width=194) (actual time=0.038..0.190 rows=51 loops=1)
        Index Cond: ((ingestion_id = '797a557d-ade4-ad47-f938-f0a8446f98b2'::uuid) AND (ROW(table_index, row_number) > ROW(0, 15000)))
        Filter: ((validation_status = 'invalid'::text) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(current_setting('app.clien …
        Rows Removed by Filter: 457
        Buffers: shared hit=24
Planning Time: 0.104 ms
Execution Time: 0.231 ms
```

## staging_resumo — Resumo do staging por situação

staging_resumo                     mediana    24.35 ms (mín 23.94, máx 24.88) · planejamento 0.15 ms ·   1023 buffers · Aggregate → Seq Scan staging_records

```
HashAggregate  (cost=2448.00..2448.04 rows=4 width=14) (actual time=24.052..24.054 rows=4 loops=1)
  Group Key: validation_status
  Batches: 1  Memory Usage: 24kB
  Buffers: shared hit=1023
  ->  Seq Scan on staging_records  (cost=0.00..2373.00 rows=15000 width=6) (actual time=0.013..19.530 rows=30000 loops=1)
        Filter: ((ingestion_id = '797a557d-ade4-ad47-f938-f0a8446f98b2'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (client_id IS NULL) THEN false WHEN (COALESCE(cu …
        Buffers: shared hit=1023
Planning Time: 0.130 ms
Execution Time: 24.079 ms
```

## trilha_por_entidade — Trilha de uma entidade (linha do tempo da transação)

trilha_por_entidade                mediana     0.12 ms (mín 0.11, máx 0.12) · planejamento 0.25 ms ·      9 buffers · Incremental Sort → Index Scan activity_logs_entity_idx → Seq Scan users

```
Incremental Sort  (cost=7.80..15.26 rows=2 width=155) (actual time=0.070..0.071 rows=4 loops=1)
  Sort Key: a.occurred_at, a.id
  Presorted Key: a.occurred_at
  Full-sort Groups: 1  Sort Method: quicksort  Average Memory: 25kB  Peak Memory: 25kB
  Buffers: shared hit=9
  ->  Nested Loop Left Join  (cost=0.41..15.17 rows=2 width=155) (actual time=0.037..0.051 rows=4 loops=1)
        Join Filter: (u.id = a.actor_user_id)
        Buffers: shared hit=9
        ->  Index Scan Backward using activity_logs_entity_idx on activity_logs a  (cost=0.41..13.93 rows=2 width=134) (actual time=0.028..0.038 rows=4 loops=1)
              Index Cond: ((entity_type = 'transaction'::text) AND (entity_id = '0dd86ad6-653b-f769-4912-b9cbfb9e662b'::text))
              Filter: (((client_id IS NULL) AND (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text)) OR CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true  …
              Buffers: shared hit=8
        ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.001..0.001 rows=1 loops=4)
              Buffers: shared hit=1
              ->  Seq Scan on users u  (cost=0.00..1.05 rows=5 width=29) (actual time=0.004..0.004 rows=1 loops=1)
                    Buffers: shared hit=1
Planning:
  Buffers: shared hit=5
Planning Time: 0.218 ms
Execution Time: 0.120 ms
```

## trilha_lista_entidade — Listagem da trilha filtrada por entidade, 1ª página

trilha_lista_entidade              mediana     0.14 ms (mín 0.13, máx 0.16) · planejamento 0.37 ms ·      9 buffers · Limit → Incremental Sort → Index Scan activity_logs_entity_idx → Seq Scan users → Seq Scan clients

```
Limit  (cost=8.41..16.48 rows=2 width=323) (actual time=0.082..0.084 rows=4 loops=1)
  Buffers: shared hit=9
  ->  Incremental Sort  (cost=8.41..16.48 rows=2 width=323) (actual time=0.082..0.083 rows=4 loops=1)
        Sort Key: l.occurred_at DESC, l.id DESC
        Presorted Key: l.occurred_at
        Full-sort Groups: 1  Sort Method: quicksort  Average Memory: 26kB  Peak Memory: 26kB
        Buffers: shared hit=9
        ->  Nested Loop Left Join  (cost=0.41..16.39 rows=2 width=323) (actual time=0.056..0.064 rows=4 loops=1)
              Join Filter: (c.id = l.client_id)
              Buffers: shared hit=9
              ->  Nested Loop Left Join  (cost=0.41..15.15 rows=2 width=342) (actual time=0.047..0.054 rows=4 loops=1)
                    Join Filter: (u.id = l.actor_user_id)
                    Buffers: shared hit=8
                    ->  Index Scan using activity_logs_entity_idx on activity_logs l  (cost=0.41..13.93 rows=2 width=329) (actual time=0.031..0.036 rows=4 loops=1)
                          Index Cond: ((entity_type = 'transaction'::text) AND (entity_id = '0dd86ad6-653b-f769-4912-b9cbfb9e662b'::text))
                          Filter: (((client_id IS NULL) AND (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text)) OR CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text …
                          Buffers: shared hit=7
                    ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.003..0.004 rows=1 loops=4)
                          Buffers: shared hit=1
                          ->  Seq Scan on users u  (cost=0.00..1.05 rows=5 width=29) (actual time=0.007..0.007 rows=1 loops=1)
                                Buffers: shared hit=1
              ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.002..0.002 rows=1 loops=4)
                    Buffers: shared hit=1
                    ->  Seq Scan on clients c  (cost=0.00..1.17 rows=2 width=39) (actual time=0.004..0.005 rows=1 loops=1)
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) …
                          Buffers: shared hit=1
Planning:
  Buffers: shared hit=8
Planning Time: 0.438 ms
Execution Time: 0.165 ms
```

## trilha_lista_cliente — Listagem da trilha de um cliente, 1ª página

trilha_lista_cliente               mediana     0.17 ms (mín 0.15, máx 0.18) · planejamento 0.32 ms ·      9 buffers · Limit → Index Scan activity_logs_listing_idx → Index Scan users_pkey → Seq Scan clients

```
Limit  (cost=0.56..16.56 rows=51 width=323) (actual time=0.053..0.105 rows=51 loops=1)
  Buffers: shared hit=9
  ->  Nested Loop Left Join  (cost=0.56..9423.92 rows=30034 width=323) (actual time=0.052..0.101 rows=51 loops=1)
        Buffers: shared hit=9
        ->  Nested Loop Left Join  (cost=0.56..8972.23 rows=30034 width=342) (actual time=0.044..0.084 rows=51 loops=1)
              Buffers: shared hit=8
              ->  Index Scan using activity_logs_listing_idx on activity_logs l  (cost=0.29..8280.51 rows=30034 width=329) (actual time=0.021..0.040 rows=51 loops=1)
                    Filter: ((client_id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND (((client_id IS NULL) AND (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text)) OR CASE WHEN (COALESCE(current_settin …
                    Buffers: shared hit=5
              ->  Memoize  (cost=0.27..0.29 rows=1 width=29) (actual time=0.001..0.001 rows=1 loops=51)
                    Cache Key: l.actor_user_id
                    Cache Mode: logical
                    Hits: 50  Misses: 1  Evictions: 0  Overflows: 0  Memory Usage: 1kB
                    Buffers: shared hit=3
                    ->  Index Scan using users_pkey on users u  (cost=0.26..0.28 rows=1 width=29) (actual time=0.020..0.020 rows=1 loops=1)
                          Index Cond: (id = l.actor_user_id)
                          Buffers: shared hit=3
        ->  Materialize  (cost=0.00..1.18 rows=1 width=39) (actual time=0.000..0.000 rows=1 loops=51)
              Buffers: shared hit=1
              ->  Seq Scan on clients c  (cost=0.00..1.18 rows=1 width=39) (actual time=0.005..0.005 rows=1 loops=1)
                    Filter: ((id = '97ed8b6b-1a8e-4b35-bcdf-c43e3b8647a8'::uuid) AND CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (id IS NULL) THEN false WHEN (COALESCE(current …
                    Buffers: shared hit=1
Planning:
  Buffers: shared hit=5
Planning Time: 0.286 ms
Execution Time: 0.166 ms
```

## trilha_lista_global — Listagem da trilha sem filtro, 1ª página (tela de logs)

trilha_lista_global                mediana     0.16 ms (mín 0.16, máx 0.16) · planejamento 0.35 ms ·      9 buffers · Limit → Index Scan activity_logs_listing_idx → Index Scan users_pkey → Seq Scan clients

```
Limit  (cost=0.56..17.04 rows=51 width=323) (actual time=0.054..0.099 rows=51 loops=1)
  Buffers: shared hit=9
  ->  Nested Loop Left Join  (cost=0.56..9727.74 rows=30103 width=323) (actual time=0.053..0.096 rows=51 loops=1)
        Join Filter: (c.id = l.client_id)
        Buffers: shared hit=9
        ->  Nested Loop Left Join  (cost=0.56..8823.30 rows=30103 width=342) (actual time=0.046..0.079 rows=51 loops=1)
              Buffers: shared hit=8
              ->  Index Scan using activity_logs_listing_idx on activity_logs l  (cost=0.29..8130.00 rows=30103 width=329) (actual time=0.026..0.041 rows=51 loops=1)
                    Filter: (((client_id IS NULL) AND (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text)) OR CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN …
                    Buffers: shared hit=5
              ->  Memoize  (cost=0.27..0.29 rows=1 width=29) (actual time=0.000..0.000 rows=1 loops=51)
                    Cache Key: l.actor_user_id
                    Cache Mode: logical
                    Hits: 50  Misses: 1  Evictions: 0  Overflows: 0  Memory Usage: 1kB
                    Buffers: shared hit=3
                    ->  Index Scan using users_pkey on users u  (cost=0.26..0.28 rows=1 width=29) (actual time=0.016..0.016 rows=1 loops=1)
                          Index Cond: (id = l.actor_user_id)
                          Buffers: shared hit=3
        ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.000..0.000 rows=1 loops=51)
              Buffers: shared hit=1
              ->  Seq Scan on clients c  (cost=0.00..1.17 rows=2 width=39) (actual time=0.005..0.005 rows=1 loops=1)
                    Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = '': …
                    Buffers: shared hit=1
Planning:
  Buffers: shared hit=8
Planning Time: 0.384 ms
Execution Time: 0.159 ms
```

## tarefas_lista_global — Tarefas sem filtro, 1ª página (tela de tarefas)

tarefas_lista_global               mediana     0.16 ms (mín 0.15, máx 0.17) · planejamento 0.40 ms ·      6 buffers · Limit → Index Scan tasks_listing_idx → Seq Scan clients → Seq Scan users

```
Limit  (cost=0.29..19.51 rows=51 width=248) (actual time=0.040..0.112 rows=51 loops=1)
  Buffers: shared hit=6
  ->  Nested Loop Left Join  (cost=0.29..5653.28 rows=15000 width=248) (actual time=0.040..0.108 rows=51 loops=1)
        Join Filter: (u.id = t.assigned_to_user_id)
        Rows Removed by Join Filter: 255
        Buffers: shared hit=6
        ->  Nested Loop Left Join  (cost=0.29..4452.21 rows=15000 width=233) (actual time=0.032..0.065 rows=51 loops=1)
              Join Filter: (c.id = t.client_id)
              Buffers: shared hit=5
              ->  Index Scan using tasks_listing_idx on tasks t  (cost=0.29..4038.54 rows=15000 width=210) (actual time=0.024..0.038 rows=51 loops=1)
                    Filter: (((client_id IS NULL) AND (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text)) OR CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN …
                    Buffers: shared hit=4
              ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.000..0.000 rows=1 loops=51)
                    Buffers: shared hit=1
                    ->  Seq Scan on clients c  (cost=0.00..1.17 rows=2 width=39) (actual time=0.005..0.005 rows=1 loops=1)
                          Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) …
                          Buffers: shared hit=1
        ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.000..0.000 rows=5 loops=51)
              Buffers: shared hit=1
              ->  Seq Scan on users u  (cost=0.00..1.05 rows=5 width=29) (actual time=0.003..0.003 rows=5 loops=1)
                    Buffers: shared hit=1
Planning:
  Buffers: shared hit=3
Planning Time: 0.347 ms
Execution Time: 0.162 ms
```

## tarefas_lista_fila — Tarefas de uma fila em dead_letter ou falha, 1ª página

tarefas_lista_fila                 mediana     0.19 ms (mín 0.18, máx 0.24) · planejamento 0.32 ms ·     19 buffers · Limit → Sort → Bitmap Heap Scan tasks → Bitmap Index Scan tasks_dispatch_idx → Seq Scan clients → Seq Scan users

```
Limit  (cost=59.63..59.64 rows=6 width=248) (actual time=0.098..0.100 rows=14 loops=1)
  Buffers: shared hit=19
  ->  Sort  (cost=59.63..59.64 rows=6 width=248) (actual time=0.098..0.099 rows=14 loops=1)
        Sort Key: t.created_at DESC, t.id DESC
        Sort Method: quicksort  Memory: 28kB
        Buffers: shared hit=19
        ->  Nested Loop Left Join  (cost=8.95..59.55 rows=6 width=248) (actual time=0.045..0.078 rows=14 loops=1)
              Join Filter: (u.id = t.assigned_to_user_id)
              Rows Removed by Join Filter: 70
              Buffers: shared hit=19
              ->  Nested Loop Left Join  (cost=8.95..58.01 rows=6 width=233) (actual time=0.037..0.060 rows=14 loops=1)
                    Join Filter: (c.id = t.client_id)
                    Buffers: shared hit=18
                    ->  Bitmap Heap Scan on tasks t  (cost=8.95..56.67 rows=6 width=210) (actual time=0.028..0.045 rows=14 loops=1)
                          Recheck Cond: ((queue = 'perfa10a1519-2'::text) AND (status = ANY ('{dead_letter,failed}'::text[])))
                          Filter: (((client_id IS NULL) AND (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text)) OR CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text …
                          Heap Blocks: exact=14
                          Buffers: shared hit=17
                          ->  Bitmap Index Scan on tasks_dispatch_idx  (cost=0.00..8.94 rows=13 width=0) (actual time=0.012..0.012 rows=14 loops=1)
                                Index Cond: ((queue = 'perfa10a1519-2'::text) AND (status = ANY ('{dead_letter,failed}'::text[])))
                                Buffers: shared hit=3
                    ->  Materialize  (cost=0.00..1.18 rows=2 width=39) (actual time=0.001..0.001 rows=1 loops=14)
                          Buffers: shared hit=1
                          ->  Seq Scan on clients c  (cost=0.00..1.17 rows=2 width=39) (actual time=0.004..0.004 rows=1 loops=1)
                                Filter: CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true WHEN (id IS NULL) THEN false WHEN (COALESCE(current_setting('app.client_scope'::text, true), '': …
                                Buffers: shared hit=1
              ->  Materialize  (cost=0.00..1.07 rows=5 width=29) (actual time=0.000..0.001 rows=5 loops=14)
                    Buffers: shared hit=1
                    ->  Seq Scan on users u  (cost=0.00..1.05 rows=5 width=29) (actual time=0.003..0.004 rows=5 loops=1)
                          Buffers: shared hit=1
Planning:
  Buffers: shared hit=3
Planning Time: 0.271 ms
Execution Time: 0.172 ms
```

## tarefas_filas_estado — Tarefas por fila e estado (painel de filas)

tarefas_filas_estado               mediana    11.87 ms (mín 11.82, máx 11.98) · planejamento 0.22 ms ·    805 buffers · Sort → Aggregate → Seq Scan tasks

```
Sort  (cost=2418.45..2418.52 rows=28 width=40) (actual time=11.827..11.829 rows=28 loops=1)
  Sort Key: queue, status
  Sort Method: quicksort  Memory: 26kB
  Buffers: shared hit=805
  ->  HashAggregate  (cost=2417.50..2417.78 rows=28 width=40) (actual time=11.794..11.798 rows=28 loops=1)
        Group Key: queue, status
        Batches: 1  Memory Usage: 24kB
        Buffers: shared hit=805
        ->  Seq Scan on tasks  (cost=0.00..2230.00 rows=15000 width=32) (actual time=0.009..5.612 rows=30000 loops=1)
              Filter: (((client_id IS NULL) AND (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text)) OR CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true  …
              Buffers: shared hit=805
Planning:
  Buffers: shared hit=3
Planning Time: 0.191 ms
Execution Time: 11.878 ms
```

## tarefas_captura — Captura da próxima tarefa pelo worker (UPDATE ... SKIP LOCKED)

tarefas_captura                    mediana     0.41 ms (mín 0.41, máx 0.52) · planejamento 0.35 ms ·    125 buffers · ModifyTable tasks → Limit → Sort → Bitmap Heap Scan tasks → Bitmap Index Scan tasks_dispatch_idx → Bitmap Index Scan tasks …

```
Update on tasks t  (cost=198.80..206.90 rows=1 width=138) (actual time=0.264..0.266 rows=1 loops=1)
  Buffers: shared hit=125
  CTE candidata
    ->  Limit  (cost=198.50..198.52 rows=1 width=42) (actual time=0.164..0.165 rows=1 loops=1)
          Buffers: shared hit=103
          ->  LockRows  (cost=198.50..198.75 rows=20 width=42) (actual time=0.163..0.164 rows=1 loops=1)
                Buffers: shared hit=103
                ->  Sort  (cost=198.50..198.55 rows=20 width=42) (actual time=0.160..0.160 rows=1 loops=1)
                      Sort Key: tasks.priority, tasks.scheduled_for, tasks.created_at
                      Sort Method: quicksort  Memory: 28kB
                      Buffers: shared hit=102
                      ->  Bitmap Heap Scan on tasks  (cost=62.40..198.40 rows=20 width=42) (actual time=0.058..0.132 rows=60 loops=1)
                            Recheck Cond: (((queue = ANY ('{perfa10a1519-0,perfa10a1519-1,perfa10a1519-2,perfa10a1519-3,perfa10a1519-4,perfa10a1519-5,perfa10a1519-6}'::text[])) AND (status = 'queued'::text) AND (scheduled_for <= now())) OR  …
                            Filter: ((assigned_to_user_id IS NULL) AND (scheduled_for <= now()) AND ((status = 'queued'::text) OR ((status = 'running'::text) AND (attempts < max_attempts))) AND (queue = ANY ('{perfa10a1519-0,perfa10a1519-1, …
                            Heap Blocks: exact=60
                            Buffers: shared hit=102
                            ->  BitmapOr  (cost=62.40..62.40 rows=40 width=0) (actual time=0.044..0.044 rows=0 loops=1)
                                  Buffers: shared hit=42
                                  ->  Bitmap Index Scan on tasks_dispatch_idx  (cost=0.00..31.41 rows=40 width=0) (actual time=0.033..0.034 rows=60 loops=1)
                                        Index Cond: ((queue = ANY ('{perfa10a1519-0,perfa10a1519-1,perfa10a1519-2,perfa10a1519-3,perfa10a1519-4,perfa10a1519-5,perfa10a1519-6}'::text[])) AND (status = 'queued'::text) AND (scheduled_for <= no …
                                        Buffers: shared hit=21
                                  ->  Bitmap Index Scan on tasks_dispatch_idx  (cost=0.00..30.98 rows=1 width=0) (actual time=0.010..0.010 rows=0 loops=1)
                                        Index Cond: ((queue = ANY ('{perfa10a1519-0,perfa10a1519-1,perfa10a1519-2,perfa10a1519-3,perfa10a1519-4,perfa10a1519-5,perfa10a1519-6}'::text[])) AND (status = 'running'::text) AND (scheduled_for <= n …
                                        Buffers: shared hit=21
  ->  Nested Loop  (cost=0.29..8.38 rows=1 width=138) (actual time=0.200..0.201 rows=1 loops=1)
        Buffers: shared hit=106
        ->  CTE Scan on candidata  (cost=0.00..0.02 rows=1 width=56) (actual time=0.167..0.167 rows=1 loops=1)
              Buffers: shared hit=103
        ->  Index Scan using tasks_pkey on tasks t  (cost=0.29..8.34 rows=1 width=26) (actual time=0.020..0.020 rows=1 loops=1)
              Index Cond: (id = candidata.id)
              Filter: (((client_id IS NULL) AND (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text)) OR CASE WHEN (COALESCE(current_setting('app.client_scope'::text, true), ''::text) = 'all'::text) THEN true  …
              Buffers: shared hit=3
Planning:
  Buffers: shared hit=6
Planning Time: 0.356 ms
Trigger tasks_set_updated_at: time=0.011 calls=1
Execution Time: 0.401 ms
```


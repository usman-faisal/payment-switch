# payment-switch

A small card payment switch. It authorises payments with an issuer over ISO 8583, records them in a double-entry ledger, and tells merchants through signed webhooks.

The problem it works on: a payment commits in one database, but the ledger and the merchant's webhook live elsewhere. If a process dies between those steps, money and records disagree. Here every later step is driven by an event that commits together with the payment.

```mermaid
flowchart LR
  client[Merchant] -->|HTTP or gRPC, API key| kong[Kong]
  dashboard[Next.js dashboard] --> kong
  assistant[AI assistant] -->|MCP| mcp[MCP server] --> kong
  kong --> api[Payments API]
  api <-->|ISO 8583 over TCP| issuer[Issuer simulator]
  api -->|payment + outbox row, one transaction| pg[(PostgreSQL)]
  pg -->|WAL| debezium[Debezium]
  debezium --> kafka[[Kafka]]
  kafka --> ledger[Ledger] --> pg
  kafka --> notifier[Notifier]
  notifier <-->|retry and dead-letter queues| rabbit[[RabbitMQ]]
  notifier -->|signed webhook| hook[Merchant endpoint]
  kong -->|access log| logstash[Logstash] --> es[(Elasticsearch)] --> kibana[Kibana]
  api & ledger & notifier -.->|OpenTelemetry| jaeger[Jaeger]
  api & ledger & notifier -.-> prom[Prometheus] -.-> grafana[Grafana]
```

## Run it

Needs Docker with about 6 GB of memory. Go 1.27 is needed only for the tests and the benchmark.

```bash
make up
```

This writes random local passwords to `.env` and starts everything. Then make a payment:

```bash
. ./.env
curl -i localhost:18000/v1/payments \
  -H "apikey: $DEMO_MERCHANT_KEY" -H "Idempotency-Key: order-1" -H "Content-Type: application/json" \
  -d '{"card_number":"4111111111111111","amount":12550,"currency":"PKR"}'
```

Amounts are in minor units. Two other test cards: `4000000000000002` is declined, and `4000000000000044` never gets an answer, so the payment is reversed.

| | |
|---|---|
| Merchant dashboard | http://localhost:13001 |
| API reference (Swagger UI) | http://localhost:18081 |
| Traces | http://localhost:16686 |
| Metrics dashboard | http://localhost:13000/d/payment-switch |
| Gateway logs | http://localhost:15601, create a data view for `gateway-*` |
| Queues | http://localhost:15672, user `switch`, password in `.env` |

`make down` removes everything, including the data.

`GET /v1/payments?status=declined&limit=20` lists payments, newest first. Pass the `next` value of a page as `after` to get the one before it.

The API is described in [`api/openapi.yaml`](api/openapi.yaml) (OpenAPI 3). The end-to-end tests compare every gateway response with it, so the reference cannot drift from what the API does.

`POST /v1/graphql` answers the same questions in GraphQL, read-only, with the same key and rate limit:

```bash
curl localhost:18000/v1/graphql -H "apikey: $DEMO_MERCHANT_KEY" -H "Content-Type: application/json" \
  -d '{"query":"{ payments(status: DECLINED, first: 5) { nodes { id amount currency createdAt } next } }"}'
```

The schema is in [schema.graphql](internal/graph/schema.graphql). Query depth and length are limited.

### gRPC

The same payments can be read over gRPC through Kong on port 18002, with the same key. The service is defined in `proto/payments/v1/payments.proto`: `GetPayment`, `ListPayments`, and `WatchPayment`, a stream that sends every status change and ends when the payment is final. With [grpcurl](https://github.com/fullstorydev/grpcurl):

```bash
. ./.env
grpcurl -plaintext -import-path proto -proto payments/v1/payments.proto \
  -H "apikey: $DEMO_MERCHANT_KEY" -d '{"id":"<payment id>"}' \
  localhost:18002 payments.v1.PaymentsService/WatchPayment
```

After changing the proto file, run `make proto`. It needs [buf](https://buf.build), `protoc-gen-go` and `protoc-gen-go-grpc`.

### Ask an assistant about a payment

`cmd/mcp` is a read-only [MCP](https://modelcontextprotocol.io) server with two tools, `list_payments` and `get_payment`. It goes through Kong with the merchant's key, so it sees what that merchant sees and nothing else. With the stack running:

```bash
go build -o bin/mcp ./cmd/mcp
. ./.env
claude mcp add payment-switch -e DEMO_MERCHANT_KEY="$DEMO_MERCHANT_KEY" -- "$PWD/bin/mcp"
```

### Kubernetes

`chart/` is a Helm chart for the API, the ledger and the notifier. PostgreSQL, Kafka, RabbitMQ and the gateway are expected to exist already. The values file lists the settings, and the credentials come from a Secret you create.

```bash
make kind-test
```

This creates a throwaway [kind](https://kind.sigs.k8s.io) cluster, installs the chart with Terraform, and restarts all three services while 300 payments are sent. It passes only if all 300 are approved and each is in the ledger once.

`deploy/terraform` is the Terraform module that installs the chart. It refuses replica counts above the number of Kafka partitions, and it takes the name of a Secret instead of its values, so credentials never reach the Terraform state. After the install, the test runs `terraform plan` again and fails if the cluster differs from the code.

## Tests

```bash
make test
make e2e
```

`make test` runs the unit tests. `make e2e` runs against the live stack and checks that:

- 20 simultaneous requests with one idempotency key create one payment
- a payment with no issuer answer is reversed and never reaches the ledger
- an event delivered to Kafka again is posted once
- every response, errors included, matches the OpenAPI document
- payments are listed in order, page by page, and the dashboard shows them without exposing the API key
- GraphQL returns the same payment as REST, and needs the API key
- a payment can be followed over gRPC until it is reversed, and a call without a key is refused
- killing the ledger, the notifier and Kafka Connect during traffic loses nothing
- a failing webhook is retried with growing delays, then dead-lettered
- one trace covers the API, the issuer call, the ledger and the webhook
- gateway logs can be found by request ID and do not contain the API key

The dashboard's tests render its components with React Testing Library, run them through axe, and check that every colour token keeps WCAG AA contrast in the light and dark themes.

CI runs both, `make kind-test` and the dashboard's own tests, plus a short fuzz run of the ISO 8583 parser.

## Design decisions

**Outbox read from the WAL.** The API never writes to Kafka itself, so it cannot save a payment and lose its event. The outbox row is inserted and deleted in the same transaction: Debezium still sees the insert in the WAL, and the table stays empty.

**At least once, with a check at the end.** Kafka may deliver an event twice. The ledger stores each event ID in the same transaction as its entries, so a repeat changes nothing. Webhooks can also arrive twice; each carries its event ID so the merchant can do the same check.

**Unknown is not declined.** When the issuer does not answer, the card may still have been charged. The payment moves to `reversing` and an ISO 8583 reversal is sent until the issuer confirms it. The same loop picks up payments left behind by an API that crashed.

**Kafka for events, RabbitMQ for deliveries.** The ledger needs ordered, replayable events. A webhook needs its own delay and attempt count, and one slow merchant should not hold up a partition. Each retry delay has its own queue with a TTL, so a long wait never blocks a short one.

**Card numbers.** Only the last four digits are stored. The hash used to detect a reused idempotency key is an HMAC, because a plain hash of a card number can be reversed by trying all of them.

## Benchmark

`GATEWAY_RATE_PER_SECOND=100000 make up`, then `make bench`: 30 seconds of approved payments through Kong. The issuer simulator waits 5 ms before it answers. Everything, including the load generator, ran on one Apple M1 Pro laptop with 8 CPUs and 7.65 GB given to Docker.

| 32 clients | Run 1 | Run 2 | Run 3 |
|---|---|---|---|
| Payments per second | 734 | 766 | 708 |
| Response p50 | 32.1 ms | 33.2 ms | 34.9 ms |
| Response p99 | 217 ms | 190 ms | 208 ms |
| Commit to ledger p50 | 1.2 s | 0.9 s | 1.4 s |
| Commit to ledger p99 | 5.3 s | 4.3 s | 4.9 s |
| Approved / posted | 22059 / 22059 | 23012 / 23012 | 21255 / 21255 |

With 8 clients it handled 297 payments per second, and the ledger was 51 ms behind at the median.

The first version read all partitions in one loop and committed each offset separately. At 32 clients the ledger fell about 28 seconds behind at the median. One worker per partition and batched offset commits brought that to about one second, at the cost of some throughput on the API side, since both now compete for the same CPUs.

## Limitations

- The issuer is a simulator and the ISO 8583 support is a small ASCII subset: nine fields, no MAC, no PIN block, no network management messages. It has not been tested against a real scheme.
- It handles test card numbers only and is not PCI DSS compliant. There is no TLS between services.
- Kafka, PostgreSQL, RabbitMQ and Elasticsearch each run as one node, so this shows recovery after a crash, not high availability.
- The dashboard has no login. It uses one merchant's key and listens on localhost only.
- The API trusts the merchant name that Kong puts in a header, so it must not be reachable without the gateway. The chart does not install a gateway or a network policy.
- `WatchPayment` polls the database four times a second for each open stream, which is fine for a few watchers and not for thousands.
- There are no refunds, captures, settlement files or currency conversion.
- Dead-lettered webhooks stay in their queue until someone looks at them. There is no replay tool.
- `processed_events` grows forever. A real system would remove rows older than the Kafka retention.

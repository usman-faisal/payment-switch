#!/bin/sh
# Installs the chart in a throwaway kind cluster, then restarts every service while payments run.
set -eu
cd "$(dirname "$0")/.."
work=$(mktemp -d)
export KUBECONFIG="$work/kubeconfig"
kind() { go run sigs.k8s.io/kind@v0.33.0 "$@"; }
cleanup() {
  status=$?
  if [ $status -ne 0 ]; then
    kubectl get pods || true
    for name in api ledger notifier connect; do kubectl logs "deploy/$name" --tail 30 || true; done
  fi
  kind delete cluster --name payment-switch || true
  rm -rf "$work"
}
trap cleanup EXIT

docker build -q -t payment-switch .
kind create cluster --name payment-switch
docker save payment-switch:latest -o "$work/image.tar"
kind load image-archive "$work/image.tar" --name payment-switch

random() { openssl rand -hex 24; }
postgres=$(random)
rabbit=$(random)
umask 077
cat > "$work/secret.env" <<EOF
POSTGRES_PASSWORD=$postgres
RABBITMQ_PASSWORD=$rabbit
WEBHOOK_SECRET=$(random)
REQUEST_HASH_KEY=$(random)
DATABASE_URL=postgres://switch:$postgres@postgres:5432/switch
AMQP_URL=amqp://switch:$rabbit@rabbitmq:5672/
EOF
kubectl create secret generic payment-switch --from-env-file="$work/secret.env"
kubectl create configmap schema --from-file=1-schema.sql=db/schema.sql --from-file=2-demo.sh=db/demo.sh
kubectl create configmap outbox --from-file=deploy/connect/outbox.json
kubectl apply -f deploy/kind/infra.yaml
kubectl wait --for=condition=available deploy --all --timeout=8m
kubectl exec deploy/kafka -- /opt/kafka/bin/kafka-topics.sh --bootstrap-server kafka:9092 \
  --create --if-not-exists --topic payment.events --partitions 6
kubectl exec deploy/connect -- curl -fsS -o /dev/null -X PUT -H "Content-Type: application/json" \
  -d @/config/outbox.json http://localhost:8083/connectors/outbox/config

# Terraform runs in a container on the cluster's own network, so it does not have to be installed.
kind get kubeconfig --internal --name payment-switch > "$work/internal"
terraform() {
  docker run --rm --network kind --user "$(id -u):$(id -g)" -e HOME=/work -v "$PWD:/repo:ro" -v "$work:/work" -w /repo/deploy/terraform \
    -e TF_DATA_DIR=/work/terraform hashicorp/terraform:1.14 "$@"
}
terraform init -input=false -lockfile=readonly
terraform apply -input=false -auto-approve -state=/work/terraform.tfstate -var kubeconfig=/work/internal
# Exit code 2 would mean that the cluster already differs from the code.
terraform plan -input=false -detailed-exitcode -state=/work/terraform.tfstate -var kubeconfig=/work/internal

# The API trusts the merchant header, which Kong sets. Here the test sets it itself.
kubectl exec deploy/simulator -- sh -c '
  i=0; approved=0
  while [ $i -lt 300 ]; do
    i=$((i + 1))
    if wget -qO- --header "X-Consumer-Username: demo" --header "Idempotency-Key: kind-$i" \
      --header "Content-Type: application/json" \
      --post-data "{\"card_number\":\"4111111111111111\",\"amount\":1500,\"currency\":\"PKR\"}" \
      http://api:8080/v1/payments | grep -q "\"status\":\"approved\""; then approved=$((approved + 1)); fi
    sleep 0.05
  done
  echo $approved' > "$work/approved" &
load=$!
sleep 2
kubectl rollout restart deploy/api deploy/ledger deploy/notifier
for name in api ledger notifier; do kubectl rollout status "deploy/$name" --timeout=2m; done
wait $load
approved=$(cat "$work/approved")

query() { kubectl exec deploy/postgres -- psql -U switch -d switch -tAc "$1"; }
i=0
until [ "$(query 'select count(*) from ledger.entries')" = $((approved * 2)) ]; do
  i=$((i + 1))
  [ $i -lt 60 ] || { echo "ledger is missing payments"; exit 1; }
  sleep 1
done
echo "approved during the restart: $approved of 300, every approved payment posted once"
[ "$approved" = 300 ]

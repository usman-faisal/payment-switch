#!/bin/sh
set -eu
umask 077
for name in POSTGRES_PASSWORD RABBITMQ_PASSWORD DEMO_MERCHANT_KEY WEBHOOK_SECRET REQUEST_HASH_KEY; do
  echo "$name=$(openssl rand -hex 24)"
done > .env

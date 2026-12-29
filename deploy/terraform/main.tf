terraform {
  required_version = ">= 1.9"
  required_providers {
    helm = {
      source  = "hashicorp/helm"
      version = "~> 3.0"
    }
  }
}

provider "helm" {
  kubernetes = {
    config_path = var.kubeconfig
  }
}

resource "helm_release" "switch" {
  name      = "switch"
  namespace = var.namespace
  chart     = "${path.module}/../../chart"
  atomic    = true
  timeout   = 180

  values = [yamlencode({
    image      = var.image
    secretName = var.secret_name
    env        = var.env
    services   = { for name, count in var.replicas : name => { replicas = count } }
  })]
}

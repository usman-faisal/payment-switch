variable "kubeconfig" {
  type        = string
  description = "Path of the kubeconfig for the target cluster."
}

variable "namespace" {
  type    = string
  default = "default"
}

variable "image" {
  type = object({
    repository = string
    tag        = string
  })
  default = {
    repository = "payment-switch"
    tag        = "latest"
  }
}

variable "secret_name" {
  type        = string
  default     = "payment-switch"
  description = "Existing Secret with the credentials. They are kept out of Terraform so they never reach its state."
}

variable "env" {
  type        = map(string)
  default     = {}
  description = "Settings that replace the defaults of the chart, such as KAFKA_BROKERS."
}

variable "replicas" {
  type = map(number)
  default = {
    api      = 2
    ledger   = 2
    notifier = 2
  }

  validation {
    condition     = alltrue([for name in keys(var.replicas) : contains(["api", "ledger", "notifier"], name)])
    error_message = "Only api, ledger and notifier can be scaled."
  }

  validation {
    condition     = alltrue([for count in values(var.replicas) : count >= 1 && count <= 6])
    error_message = "Use 1 to 6 replicas: the topic has 6 partitions, so more consumers would be idle."
  }
}

variable "REGISTRY" {
  default = "ghcr.io/oatapp"
}

variable "TAG" {
  default = "latest"
}

group "default" {
  targets = [
    "all",
    "gateway",
    "logic",
    "dispatcher",
    "scheduler",
    "admin",
    "portal",
    "migrate",
  ]
}

target "common" {
  context   = "."
  platforms = ["linux/amd64", "linux/arm64"]
}

target "all" {
  inherits   = ["common"]
  dockerfile = "Dockerfile"
  tags       = ["${REGISTRY}/neopush:${TAG}"]
}

target "gateway" {
  inherits   = ["common"]
  dockerfile = "deploy/docker/gateway.Dockerfile"
  tags       = ["${REGISTRY}/neopush-gateway:${TAG}"]
}

target "logic" {
  inherits   = ["common"]
  dockerfile = "deploy/docker/logic.Dockerfile"
  tags       = ["${REGISTRY}/neopush-logic:${TAG}"]
}

target "dispatcher" {
  inherits   = ["common"]
  dockerfile = "deploy/docker/dispatcher.Dockerfile"
  tags       = ["${REGISTRY}/neopush-dispatcher:${TAG}"]
}

target "scheduler" {
  inherits   = ["common"]
  dockerfile = "deploy/docker/scheduler.Dockerfile"
  tags       = ["${REGISTRY}/neopush-scheduler:${TAG}"]
}

target "admin" {
  inherits   = ["common"]
  dockerfile = "deploy/docker/admin.Dockerfile"
  tags       = ["${REGISTRY}/neopush-admin:${TAG}"]
}

target "portal" {
  inherits   = ["common"]
  dockerfile = "deploy/docker/portal.Dockerfile"
  tags       = ["${REGISTRY}/neopush-portal:${TAG}"]
}

target "migrate" {
  inherits   = ["common"]
  dockerfile = "deploy/docker/migrate.Dockerfile"
  tags       = ["${REGISTRY}/neopush-migrate:${TAG}"]
}

variable "kea_password" {
  type      = string
  sensitive = true
}

variable "kea_client_key" {
  type      = string
  sensitive = true
}

provider "kea" {
  dhcp4 {
    address     = "https://kea.example.com:8000"
    ca_cert     = file("${path.module}/ca.pem")
    client_cert = file("${path.module}/client.pem")
    client_key  = var.kea_client_key
    username    = "terraform"
    password    = var.kea_password
  }
}

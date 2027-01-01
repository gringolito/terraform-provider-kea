variable "kea_password" {
  type      = string
  sensitive = true
}

provider "kea" {
  dhcp4 {
    address  = "http://kea.example.com:8000"
    username = "terraform"
    password = var.kea_password
  }
}

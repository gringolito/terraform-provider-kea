data "kea_dhcp4_subnet" "lan" {
  subnet = "192.0.2.0/24"
}

resource "kea_dhcp4_reservation" "printer" {
  subnet_id  = data.kea_dhcp4_subnet.lan.subnet_id
  hw_address = "00:1a:2b:3c:4d:5e"
  ip_address = cidrhost(data.kea_dhcp4_subnet.lan.subnet, 10)
}

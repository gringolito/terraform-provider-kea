resource "kea_dhcp4_subnet" "lan" {
  subnet_id = 1
  subnet    = "192.0.2.0/24"
}

resource "kea_dhcp4_reservation" "printer" {
  subnet_id  = kea_dhcp4_subnet.lan.subnet_id
  hw_address = "00:1a:2b:3c:4d:5e"
  ip_address = "192.0.2.10"
  hostname   = "printer.example.com"
}

resource "kea_dhcp4_reservation" "printer" {
  subnet_id  = 1
  hw_address = "00:1a:2b:3c:4d:5e"
  ip_address = "192.0.2.10"
  hostname   = "printer.example.com"
}

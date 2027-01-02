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

# By client identifier: the whole DHCP option 61, here a hardware type of 01 and a MAC address.
resource "kea_dhcp4_reservation" "laptop" {
  subnet_id  = 1
  client_id  = "01:00:1a:2b:3c:4d:5f"
  ip_address = "192.0.2.11"
}

# By DUID, for a client that identifies itself as RFC 4361 describes.
resource "kea_dhcp4_reservation" "server" {
  subnet_id  = 1
  duid       = "00:01:00:01:2a:3b:4c:5d:00:1a:2b:3c:4d:60"
  ip_address = "192.0.2.12"
}

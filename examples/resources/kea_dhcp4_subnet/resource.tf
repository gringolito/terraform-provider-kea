resource "kea_dhcp4_subnet" "office" {
  subnet_id = 10
  subnet    = "198.51.100.0/24"
  interface = "eth0"
  allocator = "random"

  pools = [
    { pool = "198.51.100.100-198.51.100.200" },
    { pool = "198.51.100.224/27" },
  ]
}

resource "kea_dhcp4_reservation" "nas" {
  subnet_id  = kea_dhcp4_subnet.office.subnet_id
  hw_address = "00:1a:2b:3c:4d:5f"
  ip_address = "198.51.100.10"
}

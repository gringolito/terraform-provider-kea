resource "kea_dhcp4_subnet" "office" {
  subnet_id = 10
  subnet    = "198.51.100.0/24"
  interface = "eth0"
  allocator = "random"

  options = [
    { name = "routers", data = "198.51.100.1" },
    { name = "domain-name-servers", data = "198.51.100.2, 198.51.100.3" },
    # An option the server has no name for, in hexadecimal.
    { code = 224, data = "0A:0B" },
  ]

  pools = [
    { pool = "198.51.100.100-198.51.100.200" },
    { pool = "198.51.100.224/27" },
  ]

  # Shorter leases than the server's, and a domain of its own in DNS.
  valid_lifetime     = 1800
  min_valid_lifetime = 900
  max_valid_lifetime = 3600

  ddns_send_updates      = true
  ddns_qualifying_suffix = "office.example.org."
}

resource "kea_dhcp4_reservation" "nas" {
  subnet_id  = kea_dhcp4_subnet.office.subnet_id
  hw_address = "00:1a:2b:3c:4d:5f"
  ip_address = "198.51.100.10"
}

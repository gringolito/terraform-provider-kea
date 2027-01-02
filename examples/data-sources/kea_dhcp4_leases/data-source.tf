data "kea_dhcp4_leases" "lan" {
  subnet_ids = [1]
}

output "lan_addresses_by_hostname" {
  value = {
    for lease in data.kea_dhcp4_leases.lan.leases :
    lease.hostname => lease.ip_address...
    if lease.state == "assigned" && lease.hostname != null
  }
}

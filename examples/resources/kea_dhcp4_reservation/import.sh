# By hardware address: <subnet_id>/hw-address/<hw_address>
terraform import kea_dhcp4_reservation.printer 1/hw-address/00:1a:2b:3c:4d:5e

# By client ID: <subnet_id>/client-id/<client_id>
terraform import kea_dhcp4_reservation.laptop 1/client-id/01:00:1a:2b:3c:4d:5f

# By DUID: <subnet_id>/duid/<duid>
terraform import kea_dhcp4_reservation.server 1/duid/00:01:00:01:2a:3b:4c:5d:00:1a:2b:3c:4d:60

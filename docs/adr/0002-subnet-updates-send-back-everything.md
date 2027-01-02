# A subnet update sends back what Kea reports

`subnet4-update` replaces the whole subnet, so an update starts from the subnet in `config-get` and
changes only the managed settings. Some keys Kea reports whether or not the subnet sets them, such
as the timers, the allocator and the lifetimes, and an inherited value looks the same as one set on
the subnet. The unmanaged ones are all sent back. `config-write` saves them on every subnet anyway,
so a restart has the same effect as sending them.

The allocator and the lifetimes are managed, so each is left out when the Terraform configuration
has none. `Read` leaves one null when the state has none and the server has the value the subnet
would have without it. The `ddns-*` settings need no such rule, because Kea reports them only when
the subnet sets them.

## Considered options

- **Leave out values equal to the inherited ones.** Most keys appear only when the subnet sets them,
  so this dropped overrides that happened to equal the global value.
- **Optional and computed `allocator` and lifetimes.** Removing one from the Terraform configuration
  would keep the old value on the server.
- **`subnet4-delta-add` and `subnet4-delta-del`.** A change that both adds and removes would take
  two commands, and wouldn't be atomic.

## Consequences

- Changing a global setting has to take the inherited values out of the subnets, and can't tell them
  from overrides of the same value by what Kea reports.
- Kea fills the allocator or a lifetime left out of a subnet in a shared network from the global
  settings instead of the network (seen on 3.0.5 and 3.2.1), so the network's is sent with such a
  subnet. Without a global bound, Kea reports a bound the network doesn't set as equal to the
  network's `valid-lifetime`. Such a bound is left out when the subnet manages `valid-lifetime`,
  because it could exclude the new value. A bound the network does set to its `valid-lifetime`
  looks the same, and is lost from that subnet.
- Importing a subnet whose configuration writes the global allocator, or a lifetime equal to the
  inherited one, plans one update.

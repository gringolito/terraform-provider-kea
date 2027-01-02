# A subnet update sends back what Kea reports

`subnet4-update` replaces the whole subnet, so an update starts from the subnet in `config-get` and
changes only the managed settings. Some keys Kea reports whether or not the subnet sets them, such
as the lifetimes, the timers and the allocator, and an inherited value looks the same as one set on
the subnet. They are all sent back. `config-write` saves them on every subnet anyway, so a restart
has the same effect as sending them.

The allocator is managed, so it is left out when the Terraform configuration has none. `Read` leaves
it null when the state has none and the server has the inherited one.

## Considered options

- **Leave out values equal to the inherited ones.** Most keys appear only when the subnet sets them,
  so this dropped overrides that happened to equal the global value.
- **Optional and computed `allocator`.** Removing it from the Terraform configuration would keep the
  old value on the server.
- **`subnet4-delta-add` and `subnet4-delta-del`.** A change that both adds and removes would take
  two commands, and wouldn't be atomic.

## Consequences

- Changing a global setting has to take the inherited values out of the subnets, and can't tell them
  from overrides of the same value by what Kea reports.
- Kea fills a setting left out of a subnet in a shared network from the global settings instead of
  the network (seen on 3.0.5 and 3.2.1), so the network's allocator is sent with such a subnet.
- Importing a subnet whose configuration writes the global allocator plans one update.

# The provider refuses a change Kea accepts when it would lose data

Kea's rejections are passed on as they are. The client also refuses a change, before sending it,
when Kea would accept it and something would be lost:

- a new subnet prefix that leaves reservations outside it, because Kea then fails to load the
  configuration it saved;
- a pool that covers two pools with settings of their own, because only one set could be kept.

## Consequences

- These failures appear at apply, with the provider's message, and change nothing.
- Moving the boundary between two pools with settings is refused too, although each could keep its
  own. Shrinking one pool and growing the other in a later apply keeps both.

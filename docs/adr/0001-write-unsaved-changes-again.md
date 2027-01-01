# A change Kea didn't save is written again

A change that Kea applied but couldn't save with `config-write` is lost on restart, and the plan
stays empty because the running configuration has it. We record such a change in the resource's
private state and plan an update that writes it again: Create, Update and Delete pass their outcome
to `recordWrite`, and `ModifyPlan` calls `planUnsaved`. Every resource follows this.

## Considered options

- **Only fail the apply.** The next plan is empty, so nothing saves the change.
- **Save the state of a Create that got no answer.** The resource would be tainted, and replacing it
  could delete an object that existed before, if the lost answer was a rejection.

## Consequences

- While the record exists, `Read` keeps a resource the server no longer has, so that the update or
  destroy still runs. Elsewhere, an object that is gone is removed from state.
- An Update or Delete that got no answer is recorded the same way.
- A Create that got no answer leaves nothing in state: if Kea applied it, the next apply reports
  that the object exists, and it has to be imported.

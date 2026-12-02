Orchestrate the `wip-server-contract` matter in this repo. Drive its stages and steps with subagents while you keep planning and wip state transitions yourself.

Pick it up and start with:

```sh
wip plumbing refresh wip-server-contract && wip plumbing start wip-server-contract && wip plumbing next
```

Then set the cursor (`wip plumbing next --set <locator>`) to the first unblocked step and begin dispatching work to subagents, recording findings and finishing nodes through the wip verbs as each completes.

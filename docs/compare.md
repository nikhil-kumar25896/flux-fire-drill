# Compare two bootstrap reports

Save the JSON from two offline analyses, then compare the files. For a branch review, use the same cluster, render settings, tool version and bootstrap assumptions on both sides.

```sh
mkdir -p reports
./bin/flux-fire-drill analyze --format json examples/healthy.yaml > reports/before.json
./bin/flux-fire-drill analyze --format json examples/order-cycle.yaml > reports/after.json
./bin/flux-fire-drill compare reports/before.json reports/after.json
```

The second analysis and the comparison both exit 2 in this example. Run the commands individually if your shell stops on nonzero exits. The comparison shows one new cycle and one added dependency. The platform now waits for the apps that already wait for it.

## Reading the changes

- A cycle witness is one concrete path through a cycle group. A different path can replace an old one while the group stays blocked. Check the resource states alongside the paths.
- Unknowns are distinct resources with unresolved findings, including resources inside cycles. An unknown can disappear because the prerequisite was satisfied or the resource was removed. Check the membership changes to tell which happened.
- Dependencies point from consumer to prerequisite. Counts use distinct pairs. A change to the reference field for an existing pair is listed separately. Reordering references within a list does not count as a change.
- Resource changes include the modeled startup wave. These numbers describe dependency order. They carry no timing estimate.
- A warning appears when the saved assumptions, seed set or operator selection differs. This is expected when comparing scenarios. In a branch review, confirm that the difference was intentional.

The exit code follows the **after** verdict, even for identical reports. Clear returns 0, blocked returns 2 and incomplete returns 3. Invalid input or output returns 1. The command expects regular files up to 16 MiB each and checks the JSON structure, node states, dependencies, cycle paths and verdict for consistency. It does not re-render manifests or contact a cluster.

The comparison prints resource identifiers. It omits file origins, free-form messages and raw assumptions. Treat the input reports and the output as potentially sensitive.

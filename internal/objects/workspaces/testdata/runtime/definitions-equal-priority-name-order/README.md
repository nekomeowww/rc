# definitions-equal-priority-name-order

NOTICE: pins current behavior; ADR 0016 changes it.

Two RuntimeDefinitions match at the same priority. Today they apply in
ascending `metadata.name` order, so `beta` is applied after `alpha` and its
`pool.example.com/owner` value wins.

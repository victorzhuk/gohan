## ADDED Requirements

### Requirement: Fan-out inherits run-tree concurrency limit

`Fork` and `MapReduce` SHALL use the calling run's resolved `MaxParallelChildren` as the default wave cap. Concurrent waves in the same run tree SHALL share that tree cap. An explicit wave cap SHALL further restrict the wave and SHALL NOT bypass the tree cap. A bare recipe with no run limits SHALL retain the default cap of eight.

#### Scenario: overlapping waves share the run-tree cap
ID: `subflows.overlapping-wave-tree-cap`
- **WHEN** two waves overlap in a run tree with `MaxParallelChildren` set to four and no explicit wave cap
- **THEN** at most four children execute across both waves until a child finishes

#### Scenario: explicit wave cap is tighter
ID: `subflows.explicit-wave-cap`
- **WHEN** a wave specifies a cap of two under a run-tree cap of four
- **THEN** at most two children of that wave execute concurrently

#### Scenario: bare recipe keeps its default
ID: `subflows.bare-recipe-cap`
- **WHEN** a fan-out recipe runs without run limits and without an explicit wave cap
- **THEN** its default wave cap is eight

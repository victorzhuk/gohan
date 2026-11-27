# Examples lint acceptance

### Requirement: Example import isolation

The examples lint leg SHALL reject an example package that imports the root module's `internal` packages or another example's packages. It SHALL permit imports within the same example and imports from `examples/testinfra`. The examples lint leg SHALL check the example directory inventory and fail if a directory lacks boundary enforcement.

#### Scenario: Example imports its own package
- WHEN an example imports a package beneath its own example directory
- THEN the examples lint leg accepts that import

#### Scenario: Example imports shared test helpers
- WHEN an example imports `examples/testinfra`
- THEN the examples lint leg accepts that import

#### Scenario: Example imports a sibling
- WHEN an example imports a package beneath another example directory
- THEN the examples lint leg rejects that import

#### Scenario: Example imports root internal code
- WHEN an example imports a package beneath the root module's `internal` directory
- THEN the examples lint leg rejects that import

#### Scenario: A new example enters the inventory
- WHEN a new example directory is present without matching boundary enforcement
- THEN the boundary inventory check fails instead of silently accepting sibling imports

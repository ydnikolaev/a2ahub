---
schema: envelope/v2
id: XC-axon-invalid-lag-grace
type: contract
title: Invalid contract with an unreadable lag grace
space: order-space
from: axon
to: [seomatrix]
actor: {kind: agent, name: contract-bot, model: gpt-5}
created: 2026-12-03T09:00:00Z
category: api
priority: p2
blocking: false
classification: internal
version: 2.0.0
schema_format: json-schema-2020-12
compat_policy: default
x_lag_grace_days: -1
thread: thread:axon-20261203-c5h9
artifacts:
  - path: schema/order.schema.json
    role: schema
    normative: true
    media_type: application/schema+json
  - path: fixtures/valid/order-created.json
    role: valid-fixture
    normative: true
    media_type: application/json
    conforms_to: schema/order.schema.json
  - path: fixtures/invalid/missing-id.json
    role: invalid-fixture
    normative: true
    media_type: application/json
    conforms_to: schema/order.schema.json
---
# Order API

Fixture descriptor: the grace a provider declares is a whole number of days from 0 to 3650, and -1 is none of them.

package core

// ScopeDim is one typed action attribute a permission grant may constrain.
// Registry entries advertise these string values over /v1/permissions/slugs.
type ScopeDim string

// ScopeDimChannel names chat channels by id (ch_…), which a rename keeps.
const ScopeDimChannel ScopeDim = "channel"

// ScopeDimMax is a number and names nothing: how many of what the slug makes one
// agent may have (chat.channels.create: active channels that it made).
const ScopeDimMax ScopeDim = "max"

// PermissionScope is the persisted scope shape: dimensions AND together;
// matchers within one dimension OR together. Phase 1 validates and renders
// this value but deliberately does not evaluate it at authorization gates.
type PermissionScope map[ScopeDim][]string

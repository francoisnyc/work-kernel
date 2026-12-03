package typedef

// Services (Ask a person, step 4): a service, service:<id>, is a program
// that runs as a server and acts as itself, for nobody. It is closed by
// default: it creates Items only of a Type whose `services` names it,
// writes only fields whose writable_by names it, and makes only moves
// whose `allowed` lets it in (creator, principal:service:<id>, or a
// field: that holds it).
//
// Phase B: the key and the writable_by entry are parsed and stored; their
// load checks come in Phase C.

// ServicePrefix starts a service principal's ID: service:<id>.
const ServicePrefix = "service:"

// CodeUnknownService: a writable_by entry service:<id>, or an allowed
// entry principal:service:<id>, names a service the Type's `services`
// does not list. A service reads only the Items it created, so one the
// key does not list could never use the entry.
const CodeUnknownService Code = "UNKNOWN_SERVICE"

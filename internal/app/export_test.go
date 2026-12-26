package app

// AuditBytes gives the size expression of an audit event to the tests, so they
// measure events the way the storage page does.
func AuditBytes() string { return auditBytes() }

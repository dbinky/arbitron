// Package apimap converts domain values into adapter/apidto response types.
// It is the single home of the response projections and their redaction
// rules (submitter identity, webhook secrets, Teams webhook URLs) and, from
// phase 1 task 5, of the shared error classifier. It may import domain/...
// and adapter/apidto, nothing else under adapter/.
package apimap

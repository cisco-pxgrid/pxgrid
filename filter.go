package pxgrid

import (
	"fmt"

	"github.com/jmespath/go-jmespath"
)

// ValidateFilter checks that expr is valid JMESPath syntax. pxGrid (ISE
// 3.3+) accepts a JMESPath "filter" on some queries and subscriptions.
func ValidateFilter(expr string) error {
	if _, err := jmespath.Compile(expr); err != nil {
		return fmt.Errorf("invalid JMESPath filter syntax: %w", err)
	}
	return nil
}

// QueryRequest is the common body for incremental and filtered queries such
// as getSessions and getBindings. Empty fields are omitted.
type QueryRequest struct {
	StartTimestamp string `json:"startTimestamp,omitempty"`
	Filter         string `json:"filter,omitempty"`
}

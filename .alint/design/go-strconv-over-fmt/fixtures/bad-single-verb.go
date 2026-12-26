package fixtures

import (
	"fmt"
	"strings"
)

func cycleError(names []string) error {
	// alint-expect: 1 verb: a plain %s of a string with no %w; use errors.New with concatenation
	return fmt.Errorf("module table has a cycle: %s", strings.Join(names, " -> "))
}

func countLabel(count int) string {
	// alint-expect: 1 verb: a bare %d of an int; use strconv.Itoa
	return fmt.Sprintf("%d", count)
}

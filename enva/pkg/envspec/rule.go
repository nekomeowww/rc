package envspec

// Rule names the kind of validation rule a FieldError reports.
type Rule string

const (
	// RuleRequired reports a field that must be set.
	RuleRequired Rule = "required"
	// RuleEnum reports a value outside its enumeration.
	RuleEnum Rule = "enum"
	// RuleExclusive reports fields of which exactly one must be set.
	RuleExclusive Rule = "exclusive"
	// RuleFormat reports a value that does not parse, such as a duration,
	// file mode, or environment variable name.
	RuleFormat Rule = "format"
	// RulePath reports a path that is not absolute, not clean, traverses
	// upward, or points outside where it may.
	RulePath Rule = "path"
	// RuleUnique reports a value that repeats another list item's value.
	RuleUnique Rule = "unique"
	// RuleDisjoint reports overlay mount paths that nest.
	RuleDisjoint Rule = "disjoint"
	// RuleSize reports a value larger than its limit.
	RuleSize Rule = "size"
)

// String returns the rule name.
func (r Rule) String() string {
	return string(r)
}

package fixtures

import "fmt"

type ref struct {
	Namespace string
	Name      string
}

func objectKey(namespace, name string) string {
	return fmt.Sprintf("%s/%s", namespace, name) // alint-expect: only string concatenation; use namespace + "/" + name
}

func podName(prefix string, ordinal int) string {
	return fmt.Sprintf("%s-%d", prefix, ordinal) // alint-expect: string plus integer; use prefix + "-" + strconv.Itoa(ordinal)
}

func unknownMode(mode string) error {
	return fmt.Errorf("unknown mode %s", mode) // alint-expect: no %w; use errors.New("unknown mode " + mode)
}

func quotedRef(r ref) string {
	return fmt.Sprintf("ref %q", r.Name) // alint-expect: %q of a string field; use "ref " + strconv.Quote(r.Name)
}

func emptyName() error {
	return fmt.Errorf("name must not be empty") // alint-expect: no verbs at all; use errors.New
}

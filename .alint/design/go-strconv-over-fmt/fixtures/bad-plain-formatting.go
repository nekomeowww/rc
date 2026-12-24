package fixtures

import "fmt"

type ref struct {
	Namespace string
	Name      string
}

func objectKey(namespace, name string) string {
	return fmt.Sprintf("%s/%s", namespace, name) // alint-expect: two plain %s of strings; use namespace + "/" + name
}

func replicaLabel(replicas int) string {
	return fmt.Sprintf("%d", replicas) // alint-expect: bare %d conversion; use strconv.Itoa(replicas)
}

func unknownMode(mode string) error {
	return fmt.Errorf("unknown mode %s", mode) // alint-expect: one %s of a string and no %w; use errors.New("unknown mode " + mode)
}

func waitingMessage(r ref) string {
	return fmt.Sprintf("Waiting for PersistentVolumeClaim %s to be deleted", r.Name) // alint-expect: one %s of a string field; use "Waiting for PersistentVolumeClaim " + r.Name + " to be deleted"
}

func displayName(r ref) string {
	return fmt.Sprint(r.Name) // alint-expect: fmt.Sprint of a string; use r.Name
}

type overlay struct {
	Name string
}

func notBuilt(o overlay) error {
	return fmt.Errorf("overlay %s was not built", o.Name) // alint-expect: one %s of a string field and no %w; use errors.New("overlay " + o.Name + " was not built")
}

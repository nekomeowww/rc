package sample

type Box[T any] struct{ Value T }
type Other struct{}

func (Box[T]) Read()           {}
func (Other) Read()            {}
func register(callback func()) { callback() }
func generic[T, U any]()       {}

func Start(box Box[int]) {
	box.Read()
	box.Read()
	register(Other{}.Read)
	generic[int, string]()
	go func() { Start(box) }()
}

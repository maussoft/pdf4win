package engine

import (
	"errors"
	"testing"
)

type fake struct{ Document }

func TestLoadTriesEveryAdapter(t *testing.T) {
	saved := openers
	defer func() { openers = saved }()

	broken := errors.New("the book is damaged")
	notMine := func(data []byte, name, password string) (Document, error) { return nil, ErrUnsupported }
	fails := func(data []byte, name, password string) (Document, error) { return nil, broken }
	reads := func(data []byte, name, password string) (Document, error) { return fake{}, nil }

	openers = []Opener{notMine, fails, reads}
	if _, err := Load(nil, "a.zip", ""); err != nil {
		t.Errorf("the adapter after one that failed is not tried: %v", err)
	}
	openers = []Opener{notMine, fails, notMine}
	if _, err := Load(nil, "a.zip", ""); err != broken {
		t.Errorf("the error is %v, want the one of the adapter that knew the file", err)
	}
	openers = []Opener{notMine, notMine}
	if _, err := Load(nil, "a.bin", ""); !errors.Is(err, ErrUnsupported) {
		t.Errorf("the error is %v, want that the file is not supported", err)
	}
	wrong := func(data []byte, name, password string) (Document, error) { return nil, ErrPassword }
	openers = []Opener{wrong, fails}
	if _, err := Load(nil, "a.pdf", ""); !errors.Is(err, ErrPassword) {
		t.Errorf("the error is %v, want the first one", err)
	}
}

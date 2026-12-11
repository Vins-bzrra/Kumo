package dmm

import (
	"os"
	"testing"
)

func TestParseSample(t *testing.T) {
	page, err := os.ReadFile("testdata/sample.html")
	if err != nil {
		t.Fatal(err)
	}
	list, err := Parse(page)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) < 10 {
		t.Fatalf("esperava várias entradas, veio %d", len(list))
	}
	first := list[0]
	if first.Name != "Yu-Gi-Oh! Arc-V Amazon Web-DL" || first.Hash != "cbcac562c4aa0f2b3588464ffc9a088c737f024c" || first.Size != 188826186661 {
		t.Fatalf("primeira entrada errada: %+v", first)
	}
}

func TestParseRemoteOnly(t *testing.T) {
	page, err := os.ReadFile("testdata/edge.html")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(page); err != ErrNoData {
		t.Fatalf("esperava ErrNoData, veio %v", err)
	}
}

func TestParseEmpty(t *testing.T) {
	if _, err := Parse([]byte(`<html><iframe src="a"></iframe></html>`)); err != ErrNoData {
		t.Fatalf("esperava ErrNoData, veio %v", err)
	}
}

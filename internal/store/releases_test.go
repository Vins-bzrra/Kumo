package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func open(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "kumo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestDMMSearch(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	norm := func(s string) string { return strings.ToLower(strings.NewReplacer(".", " ", "-", " ").Replace(s)) }
	list := []DMMTorrent{
		{Name: "The.Matrix.1999.1080p.BluRay.x264", Hash: strings.Repeat("a", 40), Size: 10},
		{Name: "Matrix.Reloaded.2003.1080p", Hash: strings.Repeat("b", 40), Size: 20},
		{Name: "The Walking Dead S01 1080p", Hash: strings.Repeat("c", 40), Size: 30},
	}
	n, err := st.SaveDMMList(ctx, "a.html", "sha1", list, norm)
	if err != nil || n != 3 {
		t.Fatalf("SaveDMMList = %d, %v", n, err)
	}
	// A mesma hash em outra lista não duplica.
	if n, _ := st.SaveDMMList(ctx, "b.html", "sha2", list[:1], norm); n != 0 {
		t.Fatalf("hash repetida entrou de novo: %d", n)
	}
	if tor, lists := st.DMMCount(ctx); tor != 3 || lists != 2 {
		t.Fatalf("DMMCount = %d, %d", tor, lists)
	}
	got, err := st.SearchDMM(ctx, "the matrix", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Hash != list[0].Hash {
		t.Fatalf("frase \"the matrix\": %+v", got)
	}
	got, _ = st.SearchDMM(ctx, "matrix", 10)
	if len(got) != 2 {
		t.Fatalf("\"matrix\" devia achar 2, achou %d", len(got))
	}
	// Aspas no título não quebram a consulta.
	if _, err := st.SearchDMM(ctx, `o "filme"`, 10); err != nil {
		t.Fatal(err)
	}
	lists, _ := st.DMMLists(ctx)
	if lists["a.html"] != "sha1" {
		t.Fatalf("DMMLists = %v", lists)
	}
}

func TestFound(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	f := Found{Hash: "h1", Title: "Show S01E02", Indexer: "DMM", Size: 5, Episodes: []Key{{1, 2}}}
	if err := st.SaveFound(ctx, "tt1", []Found{f}); err != nil {
		t.Fatal(err)
	}
	f.Seeders = 9
	if err := st.SaveFound(ctx, "tt1", []Found{f}); err != nil {
		t.Fatal(err)
	}
	got, err := st.FoundFor(ctx, "tt1")
	if err != nil || len(got) != 1 {
		t.Fatalf("FoundFor = %v, %v", got, err)
	}
	if got[0].Seeders != 9 || len(got[0].Episodes) != 1 || got[0].Episodes[0] != (Key{1, 2}) {
		t.Fatalf("found errado: %+v", got[0])
	}
	if other, _ := st.FoundFor(ctx, "tt2"); len(other) != 0 {
		t.Fatalf("vazou para outro item: %v", other)
	}
}

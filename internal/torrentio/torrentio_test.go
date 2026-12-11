package torrentio

import "testing"

func TestParse(t *testing.T) {
	r, ok := parse("Jogos Vorazes A Esperança O Final 2016 1080p Bluray Dublado - WWW.THEPIRATEFILMES.COM\n👤 12 💾 2.94 GB ⚙️ ThePirateBay",
		"71AD9406AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	gb := 2.94
	if !ok || r.Title != "Jogos Vorazes A Esperança O Final 2016 1080p Bluray Dublado - WWW.THEPIRATEFILMES.COM" ||
		r.Hash != "71ad9406aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || r.Seeders != 12 || r.Source != "ThePirateBay" || r.Size != int64(gb*(1<<30)) {
		t.Fatalf("parse errado: %+v", r)
	}
	// Pack de série: a segunda linha é o arquivo, o nome continua sendo o do torrent.
	r, ok = parse("Breaking Bad S01 1080p\nBreaking Bad S01E01 Pilot.mkv\n👤 78 💾 9.53 GB ⚙️ Comando\n🇧🇷", "a584351126afcf50d32be068f3c9a62550d41ecc")
	if !ok || r.Title != "Breaking Bad S01 1080p" || r.Source != "Comando" || r.Seeders != 78 {
		t.Fatalf("pack errado: %+v", r)
	}
	if _, ok := parse("sem hash", "xyz"); ok {
		t.Fatal("hash inválido devia ser ignorado")
	}
}

package files

import (
	"archive/zip"
	"bytes"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/encoding/charmap"
)

// oldZip is an archive whose names are written in a code page with nothing said of it, as Windows writes them; a name
// that begins with "utf8:" is declared as UTF-8, one with "raw:" is written in UTF-8 undeclared, as macOS does.
func oldZip(t *testing.T, page *charmap.Charmap, names []string) (*zip.Reader, []string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	var want []string
	for _, name := range names {
		h := &zip.FileHeader{Name: name, NonUTF8: true}
		if rest, ok := strings.CutPrefix(name, "utf8:"); ok {
			h.Name, h.NonUTF8 = rest, false
		} else if rest, ok := strings.CutPrefix(name, "raw:"); ok {
			h.Name = rest
		} else {
			raw, err := page.NewEncoder().String(name)
			if err != nil {
				t.Fatalf("%q is not in the page: %v", name, err)
			}
			h.Name = raw
			name = strings.ReplaceAll(name, `\`, "/")
		}
		want = append(want, strings.TrimPrefix(strings.TrimPrefix(name, "utf8:"), "raw:"))
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("x"))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil && len(zr.File) == 0 {
		t.Fatal(err)
	}
	return zr, want
}

func TestOldNamesOfAZipAreReadByTheirBytes(t *testing.T) {
	ru, us, west := charmap.CodePage866, charmap.CodePage437, charmap.CodePage850
	for _, c := range []struct {
		page  *charmap.Charmap
		names []string
	}{
		// Russian names, long and short, a word of capitals, with digits, signs and Latin words around.
		{ru, []string{"Отчёт.txt"}},
		{ru, []string{"Договор №5 от 12.03.docx"}},
		{ru, []string{"Акт№5.pdf"}},
		{ru, []string{"ИТОГИ_2025.xlsx"}},
		{ru, []string{"ДОГОВОР.pdf"}},
		{ru, []string{"КНИГИ.zip"}},
		{ru, []string{"СССР.txt"}},
		{ru, []string{"Фото/лето/море.jpg"}},
		{ru, []string{`Фото\лето\море.jpg`}},
		{ru, []string{"ОтчётИтог.txt"}},
		{ru, []string{"Webинар.mp4"}},
		{ru, []string{"не.txt"}},
		{ru, []string{"Он.txt"}},
		{ru, []string{"вес.txt"}},
		{ru, []string{"подъезд.jpg"}},
		{ru, []string{"Їжак.txt"}},
		// Names that say nothing by themselves are read as the others of the archive.
		{ru, []string{"да.txt", "ТЗv2.docx", "я.png", "РЖД.txt", "Смета.xlsx"}},
		// Three letters that happen to be one character of UTF-8, and a name another program added in UTF-8.
		{ru, []string{"сон.txt", "том 1/раб.txt", "Привет.txt", "utf8:Zoë – копия.txt", "raw:Отчёт – копия.txt", "raw:大.txt", "raw:😀.png"}},
		// Whole names that happen to be valid UTF-8, alone in their archive.
		{ru, []string{"резюме.doc"}},
		{ru, []string{"чек.jpg"}},
		{ru, []string{"Ёлка.jpg"}},
		{ru, []string{"сон.txt"}},
		{ru, []string{"тип.txt", "ход.txt"}},
		{ru, []string{"сон и чек.txt"}},

		// The same names of a program that writes UTF-8 without saying so.
		{ru, []string{"raw:天.txt"}},
		{ru, []string{"raw:室.txt"}},
		{ru, []string{"raw:審.txt"}},
		{ru, []string{"raw:मन.txt"}},
		{ru, []string{"raw:😀.png"}},
		{ru, []string{"raw:⬛.png"}},
		{ru, []string{"raw:祪.txt", "raw:中文.txt"}},
		{ru, []string{"raw:Отчёт.txt", "raw:café.txt", "raw:тип.txt"}},

		// Western names: letters among plain ones, at either end of a word, two in a row, alone.
		{us, []string{"Käse.txt"}},
		{us, []string{"Übung für Anfänger.pdf"}},
		{us, []string{"Müller & Söhne.docx"}},
		{us, []string{"Straße.jpg"}},
		{us, []string{"café.txt"}},
		{us, []string{"à la carte.txt"}},
		{us, []string{"créées.txt"}},
		{us, []string{"mañana/niño.txt"}},
		{us, []string{"más allá.txt"}},
		{us, []string{"Ångström.txt"}},
		{us, []string{"é.txt"}},
		{us, []string{"1º ano.txt"}},
		{us, []string{"½ kg.txt"}},
		{us, []string{"äöü.txt"}},
		{us, []string{"äöüß.txt"}},
		{us, []string{"ÄÖÜ.txt"}},
		{us, []string{"ÅÄÖ.txt"}},
		{us, []string{"áéíóú.txt"}},
		{us, []string{"π.txt"}},
		{us, []string{"┌──┐.txt"}},
		{us, []string{"raw:大.txt", "Käse.txt"}},
	} {
		t.Run(strings.Join(c.names, "|"), func(t *testing.T) {
			t.Setenv("RUNTIME_LOCALE", "en")
			zr, want := oldZip(t, c.page, c.names)
			page := zipPageOf(zr.File)
			var got []string
			for _, f := range zr.File {
				got = append(got, page.name(f))
			}
			if !slices.Equal(got, want) {
				t.Errorf("read as %q", got)
			}
		})
	}

	// The locale decides only where the bytes do not.
	for _, c := range []struct {
		page         *charmap.Charmap
		name, en, ru string
	}{
		{ru, "да.txt", "ñá.txt", "да.txt"},
		{ru, "ТЗv2.docx", "Æçv2.docx", "ТЗv2.docx"},
		{ru, "я.txt", "∩.txt", "я.txt"},
		// These three letters are an everyday character of Chinese and Japanese.
		{ru, "ход.txt", "室.txt", "ход.txt"},
		{ru, "чек.jpg", "чек.jpg", "чек.jpg"},
		{ru, "Смета.xlsx", "Смета.xlsx", "Смета.xlsx"},
		{us, "Käse.txt", "Käse.txt", "Käse.txt"},
		{us, "café.txt", "café.txt", "café.txt"},
		{us, "Übung.txt", "Übung.txt", "Übung.txt"},
		// CP850 differs from CP437 in capitals and signs, and is not taken for Russian.
		{west, "Informações.txt", "InformaçΣes.txt", "InformaçΣes.txt"},
	} {
		for loc, want := range map[string]string{"en": c.en, "ru": c.ru} {
			t.Setenv("RUNTIME_LOCALE", loc)
			zr, _ := oldZip(t, c.page, []string{c.name})
			if got := zipPageOf(zr.File).name(zr.File[0]); got != want {
				t.Errorf("%s, locale %s: read as %q, want %q", c.name, loc, got, want)
			}
		}
	}
}

package render

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// TestDrawGolden redraws screens whose text the cell filter keeps whole
// and compares the bytes with what the renderer wrote before the filter
// (testdata/*.golden, made by the renderer of main at e907c88; the
// devanagari and kana files by main's at a811ab5): the
// filter costs clean text nothing, not even a cursor move. 120 columns,
// so cursor moves past column 100 are among them. To rewrite the files,
// pass the flag to the test binary, after the package:
//
//	go test ./internal/render -run TestDrawGolden -args -update
func TestDrawGolden(t *testing.T) {
	screens := append(drawScreens[:len(drawScreens):len(drawScreens)],
		screen{"styled", "\x1b[1;38;5;123;48;2;200;100;7ma\x1b[0;3;4;97mb\x1b[0m c\x1b[7;38;2;1;2;255m日\x1b[0m", false, true, 0})
	for _, s := range screens {
		if !s.clean {
			continue
		}
		t.Run(s.name, func(t *testing.T) {
			f := s.frame(t, 120, 8)
			f.Cursor = Cursor{X: 110, Y: 7, Visible: true, Shape: 5}
			for _, tc := range []bool{false, true} {
				var out bytes.Buffer
				r := New(&out)
				r.Truecolor = tc
				if err := r.Draw(f); err != nil {
					t.Fatal(err)
				}
				name := s.name + ".golden"
				if tc {
					name = s.name + "-truecolor.golden"
				}
				path := filepath.Join("testdata", name)
				if *update {
					if err := os.MkdirAll("testdata", 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
						t.Fatal(err)
					}
					continue
				}
				want, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(out.Bytes(), want) {
					t.Errorf("%s: wrote\n%q\nwant\n%q", name, out.Bytes(), want)
				}
			}
		})
	}
}

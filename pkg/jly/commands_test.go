package jly

import (
	"errors"
	"testing"
)

func ip(i int) *int { return &i }

func TestOpBuild(t *testing.T) {
	cases := []struct {
		op   Op
		want string
		err  error
	}{
		{Op{Op: "ls"}, "/ls", nil},
		{Op{Op: "back"}, "/back", nil},
		{Op{Op: "deleteall"}, "/deleteall", nil},
		{Op{Op: "cd", Index: ip(1)}, "/cd 1", nil},
		{Op{Op: "cd"}, "", ErrBadIndex},
		{Op{Op: "cd", Index: ip(-1)}, "", ErrBadIndex},
		{Op{Op: "upload", Index: ip(2)}, "/upload 2", nil},
		{Op{Op: "mkdir", Name: "  tgdown test dos "}, "/mkdir tgdown test dos", nil},
		{Op{Op: "mkdir", Name: "películas 2026"}, "/mkdir películas 2026", nil},
		// Regla real del bot: sin símbolos.
		{Op{Op: "mkdir", Name: "tgdown_test"}, "", ErrBadFolderName},
		{Op{Op: "mkdir", Name: "  "}, "", ErrBadFolderName},
		{Op{Op: "rm", Index: ip(3)}, "/rm 3", nil},
		{Op{Op: "rm", Index: ip(0), To: ip(2)}, "/rm 0-2", nil},
		{Op{Op: "rm", Index: ip(2), To: ip(2)}, "/rm 2", nil},
		{Op{Op: "rm", Index: ip(3), To: ip(1)}, "", ErrBadRange},
		{Op{Op: "move", Index: ip(1), To: ip(0)}, "/mv 1 0", nil},
		{Op{Op: "move", Index: ip(1), To: ip(1)}, "", ErrBadIndex},
		{Op{Op: "rename", Index: ip(2), Name: "prueba.dat"}, "/mv 2 prueba.dat", nil},
		// Un nombre que empieza por dígito sería «mover a la carpeta N».
		{Op{Op: "rename", Index: ip(2), Name: "2024.mkv"}, "", ErrBadName},
		{Op{Op: "rename", Index: ip(2), Name: "a/b"}, "", ErrBadName},
		{Op{Op: "seven", Index: ip(0)}, "/seven 0", nil},
		{Op{Op: "seven", Index: ip(0), SizeMB: 1500}, "/seven 0 1500", nil},
		{Op{Op: "seven", Index: ip(0), Password: "hello"}, "/seven 0 hello", nil},
		{Op{Op: "seven", Index: ip(0), SizeMB: 1500, Password: "hello"}, "/seven 0 1500 hello", nil},
		{Op{Op: "seven", Index: ip(0), Password: "he llo"}, "", ErrBadPassword},
		{Op{Op: "seven", Index: ip(0), Password: "1234"}, "", ErrBadPassword},
		{Op{Op: "seven", Index: ip(0), SizeMB: -5}, "", ErrBadSize},
		// El bot rechaza partes de menos de 50 MB.
		{Op{Op: "seven", Index: ip(0), SizeMB: 1}, "", ErrBadSize},
		{Op{Op: "seven", Index: ip(0), SizeMB: 49}, "", ErrBadSize},
		{Op{Op: "seven", Index: ip(0), SizeMB: 50}, "/seven 0 50", nil},
		{Op{Op: "format"}, "", ErrUnknownOp},
	}
	for _, c := range cases {
		got, err := c.op.Build()
		if !errors.Is(err, c.err) || got != c.want {
			t.Errorf("%+v: got (%q, %v), want (%q, %v)", c.op, got, err, c.want, c.err)
		}
	}
}

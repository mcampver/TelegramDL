package jly

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Errores de validación. El servidor los traduce a mensajes para el usuario.
var (
	ErrBadIndex      = errors.New("jly: invalid index")
	ErrBadRange      = errors.New("jly: invalid range")
	ErrBadFolderName = errors.New("jly: folder name may only contain letters, digits and spaces")
	ErrBadName       = errors.New("jly: invalid file name")
	ErrBadPassword   = errors.New("jly: password may not contain spaces")
	ErrBadSize       = errors.New("jly: split size must be between 50 and 1000000 MB")
	ErrUnknownOp     = errors.New("jly: unknown operation")
)

// MinSplitMB es el tamaño de parte más pequeño que acepta /seven.
const MinSplitMB = 50

// Op es una operación de la Pyroshell pedida desde el panel.
type Op struct {
	Op       string `json:"op"`
	Index    *int   `json:"index,omitempty"`
	To       *int   `json:"to,omitempty"`      // fin del rango en rm, destino en move
	Name     string `json:"name,omitempty"`    // mkdir / rename
	SizeMB   int    `json:"size_mb,omitempty"` // seven: tamaño de cada parte
	Password string `json:"password,omitempty"`
}

// validFolderName aplica la regla que impone el bot a /mkdir (capturado:
// «El nombre solo puede contener letras, números y espacios, sin símbolos»).
func validFolderName(name string) bool {
	if strings.TrimSpace(name) == "" {
		return false
	}
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != ' ' {
			return false
		}
	}
	return true
}

// validFileName rechaza lo que rompería el comando: vacío, saltos de línea o
// separadores de ruta. Un nombre que empiece por dígito se confundiría con
// «mover dentro de la carpeta N» en /mv, así que también se rechaza.
func validFileName(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, "/\\\n\r") {
		return false
	}
	if name[0] >= '0' && name[0] <= '9' {
		return false
	}
	return true
}

func needIndex(p *int) (int, error) {
	if p == nil || *p < 0 {
		return 0, ErrBadIndex
	}
	return *p, nil
}

// Build convierte la operación en el texto exacto que se le envía al bot.
func (o Op) Build() (string, error) {
	switch o.Op {
	case "ls":
		return "/ls", nil
	case "back":
		return "/back", nil
	case "deleteall":
		return "/deleteall", nil
	case "cd", "upload":
		i, err := needIndex(o.Index)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("/%s %d", o.Op, i), nil
	case "mkdir":
		name := strings.TrimSpace(o.Name)
		if !validFolderName(name) {
			return "", ErrBadFolderName
		}
		return "/mkdir " + name, nil
	case "rm":
		i, err := needIndex(o.Index)
		if err != nil {
			return "", err
		}
		if o.To == nil || *o.To == i {
			return fmt.Sprintf("/rm %d", i), nil
		}
		if *o.To < i {
			return "", ErrBadRange
		}
		return fmt.Sprintf("/rm %d-%d", i, *o.To), nil
	case "move":
		i, err := needIndex(o.Index)
		if err != nil {
			return "", err
		}
		to, err := needIndex(o.To)
		if err != nil || to == i {
			return "", ErrBadIndex
		}
		return fmt.Sprintf("/mv %d %d", i, to), nil
	case "rename":
		i, err := needIndex(o.Index)
		if err != nil {
			return "", err
		}
		name := strings.TrimSpace(o.Name)
		if !validFileName(name) {
			return "", ErrBadName
		}
		return fmt.Sprintf("/mv %d %s", i, name), nil
	case "seven":
		i, err := needIndex(o.Index)
		if err != nil {
			return "", err
		}
		cmd := fmt.Sprintf("/seven %d", i)
		if o.SizeMB != 0 {
			// Mínimo real del bot (capturado el 2026-12-08): «de momento el
			// mínimo de compresión es 50 MB».
			if o.SizeMB < MinSplitMB || o.SizeMB > 1000000 {
				return "", ErrBadSize
			}
			cmd += fmt.Sprintf(" %d", o.SizeMB)
		}
		if pw := o.Password; pw != "" {
			if strings.ContainsAny(pw, " \t\n\r") {
				return "", ErrBadPassword
			}
			// Una contraseña solo numérica se leería como tamaño de parte.
			if isDigits(pw) {
				return "", ErrBadPassword
			}
			cmd += " " + pw
		}
		return cmd, nil
	}
	return "", ErrUnknownOp
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

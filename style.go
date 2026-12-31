package main

import (
	"fmt"
	"image/color"
	"path/filepath"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
)

var (
	cAccent, cMark, cDim, cLine, cBad, cGood, cBig color.Color
	cText, cCurBg, cMarkBg, cChip                  color.Color

	sDim, sLine, sDir, sMark, sCursor, sBad, sGood, sKey, sTitle lipgloss.Style

	kindColor [kinds]color.Color
)

func init() { setTheme(true) }

// setTheme choisit les couleurs selon le fond, sombre ou clair, du terminal.
func setTheme(dark bool) {
	c := func(onDark, onLight string) color.Color {
		if dark {
			return lipgloss.Color(onDark)
		}
		return lipgloss.Color(onLight)
	}
	cAccent, cMark, cBig = c("#5fb7ff", "#0b63b5"), c("#ffb732", "#9a5b00"), c("#ffb86b", "#a34a00")
	cDim, cLine = c("#838a99", "#656b78"), c("#4a5060", "#b4b9c4")
	cBad, cGood = c("#ff6b6b", "#c02626"), c("#8bd67a", "#2a7d1b")
	cText, cCurBg, cMarkBg = c("#ffffff", "#101318"), c("#2b4a6b", "#c5def7"), c("#3a2f17", "#fbeccb")
	cChip = c("#16181f", "#ffffff")

	st := func(c color.Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }
	sDim, sLine, sGood = st(cDim), st(cLine), st(cGood)
	sDir, sMark, sBad, sKey = st(cAccent).Bold(true), st(cMark).Bold(true), st(cBad).Bold(true), st(cAccent).Bold(true)
	sCursor = st(cText).Background(cCurBg).Bold(true)
	sTitle = lipgloss.NewStyle().Bold(true)

	kindColor = [kinds]color.Color{
		kDir:     c("#6cb6ff", "#0b63b5"),
		kVideo:   c("#c792ea", "#7a35a8"),
		kAudio:   c("#4fd1c5", "#0b746b"),
		kImage:   c("#f2a6c4", "#a8326a"),
		kArchive: c("#e5786d", "#ad3a2c"),
		kExec:    c("#8bd67a", "#2a7d1b"),
		kDoc:     c("#d4d7e0", "#2b2f38"),
		kSub:     c("#9aa0ae", "#5a606d"),
		kOther:   c("#d4d7e0", "#2b2f38"),
	}
}

// chip est une étiquette à fond coloré.
func chip(s string, bg color.Color) string {
	return lipgloss.NewStyle().Foreground(cChip).Background(bg).Bold(true).Render(" " + s + " ")
}

// gauge dessine une barre fine de n colonnes remplie à la fraction f.
func gauge(f float64, n int, c color.Color) string {
	full := int(max(0, min(1, f)) * float64(n))
	return lipgloss.NewStyle().Foreground(c).Render(strings.Repeat("━", full)) + sLine.Render(strings.Repeat("─", n-full))
}

type fileKind int

const (
	kOther fileKind = iota
	kDir
	kVideo
	kAudio
	kImage
	kArchive
	kDoc
	kSub
	kExec
	kinds
)

// Symboles présents dans les polices courantes, sans police spéciale.
var kindIcon = [kinds]string{kOther: "·", kDir: "▸", kVideo: "►", kAudio: "♪", kImage: "▣", kArchive: "◆", kDoc: "≡", kSub: "≡", kExec: "*"}

var extKind = func() map[string]fileKind {
	m := map[string]fileKind{}
	for k, s := range map[fileKind]string{
		kVideo:   "mkv mp4 avi mov m4v webm mpg mpeg ts m2ts wmv flv vob ogv",
		kAudio:   "mp3 flac ogg opus m4a aac wav wma aiff alac m4b",
		kImage:   "jpg jpeg png gif webp svg bmp tif tiff heic avif ico raw",
		kArchive: "zip tar gz tgz bz2 xz zst 7z rar iso img deb rpm",
		kDoc:     "txt md pdf doc docx odt ods odp xls xlsx ppt pptx csv epub html htm nfo log",
		kSub:     "srt ass ssa vtt sub idx",
		kExec:    "sh bash py pl rb run appimage",
	} {
		for _, e := range strings.Fields(s) {
			m["."+e] = k
		}
	}
	return m
}()

// kindOf se fie d'abord à l'extension : certains disques (NTFS, partages
// réseau) déclarent tous les fichiers exécutables.
func kindOf(e Entry) fileKind {
	if e.Dir {
		return kDir
	}
	if k, ok := extKind[strings.ToLower(filepath.Ext(e.Name))]; ok {
		return k
	}
	if e.Exec {
		return kExec
	}
	return kOther
}

var months = [...]string{"janv.", "févr.", "mars", "avr.", "mai", "juin", "juil.", "août", "sept.", "oct.", "nov.", "déc."}

// shortDate tient en 11 colonnes : « auj. 16:56 », « hier 21:14 », « 24 déc. », « août 2025 ».
func shortDate(t, now time.Time) string {
	t = t.In(now.Location())
	y, mo, d := now.Date()
	today := time.Date(y, mo, d, 0, 0, 0, 0, now.Location())
	switch {
	case !t.Before(today.AddDate(0, 0, 1)): // date dans le futur
		return t.Format("02/01/2006")
	case !t.Before(today):
		return "auj. " + t.Format("15:04")
	case !t.Before(today.AddDate(0, 0, -1)):
		return "hier " + t.Format("15:04")
	case now.Sub(t) < 300*24*time.Hour:
		return fmt.Sprintf("%d %s", t.Day(), months[t.Month()-1])
	}
	return fmt.Sprintf("%s %d", months[t.Month()-1], t.Year())
}

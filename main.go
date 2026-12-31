// filou : gestionnaire de fichiers à deux panneaux pour le terminal.
package main

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	tea "charm.land/bubbletea/v2"
)

//go:embed VERSION
var version string

func main() {
	isRoot = os.Geteuid() == 0
	dirs := os.Args[1:]
	if len(dirs) > 0 {
		switch dirs[0] {
		case "-h", "--help":
			fmt.Println("Usage : filou [dossier_gauche] [dossier_droit]\n        filou update    met à jour filou et ses plugins\n\nAppuie sur ? dans le programme pour voir les touches.")
			return
		case "-v", "--version":
			fmt.Println("filou", strings.TrimSpace(version))
			return
		case "update": // « filou ./update » ouvre un dossier de ce nom
			if len(dirs) != 1 {
				break
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
			err := runUpdate(ctx)
			interrupted := ctx.Err() != nil
			stop()
			if err != nil {
				msg := frErr(err)
				if interrupted {
					msg = "mise à jour interrompue"
				}
				fmt.Fprintln(os.Stderr, "filou :", msg)
				os.Exit(1)
			}
			return
		case "--worker": // copie en arrière-plan, voir background.go
			if len(dirs) != 2 {
				os.Exit(2)
			}
			if err := runWorker(dirs[1]); err != nil {
				fmt.Fprintln(os.Stderr, "filou :", frErr(err))
				os.Exit(1)
			}
			return
		case "--admin": // lancé par filou à travers sudo, voir admin.go
			if len(dirs) != 2 {
				os.Exit(2)
			}
			m, err := adminModel(dirs[1])
			if err != nil {
				fmt.Fprintln(os.Stderr, "filou :", frErr(err))
				os.Exit(1)
			}
			run(m)
			return
		}
	}
	if len(dirs) == 0 {
		dirs = []string{"."}
	}
	if len(dirs) == 1 {
		dirs = append(dirs, dirs[0])
	}
	for i := range dirs[:2] {
		p, err := filepath.Abs(dirs[i])
		if err == nil {
			_, err = os.ReadDir(p)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "filou : %s : %s\n", clean(dirs[i]), frErr(err))
			os.Exit(1)
		}
		dirs[i] = p
	}
	m := newModel(dirs[0], dirs[1])
	m.plugins = findPlugins(pluginDir())
	every, err := readEvery(filepath.Join(filepath.Dir(pluginDir()), "reglages"))
	if m.every = every; err != nil {
		m.warn(err.Error())
	}
	run(m)
}

func run(m *Model) {
	m.adopt()
	prog := tea.NewProgram(m)
	// Fermeture du terminal ou coupure SSH : quitter proprement.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() { <-hup; prog.Quit() }()
	_, err := prog.Run()
	// Interrompre ce qui tourne dans ce processus et laisser effacer les copies
	// partielles. Les opérations en arrière-plan continuent.
	m.cancelLocal()
	m.q.wg.Wait()
	if err != nil {
		fmt.Fprintln(os.Stderr, "filou :", err)
		os.Exit(1)
	}
}

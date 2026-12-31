# filou

Gestionnaire de fichiers à deux panneaux pour le terminal Linux, entièrement au clavier.

## Installer

    install -m 755 filou-linux-amd64 ~/.local/bin/filou    # PC ou serveur classique
    install -m 755 filou-linux-arm64 ~/.local/bin/filou    # Raspberry Pi 64 bits, NAS ARM

    filou [dossier_gauche] [dossier_droit]

## L'essentiel

| Touche | Action |
|---|---|
| flèches, Tab | naviguer, changer de panneau |
| Espace, `a`, `+` | cocher un élément, tout, par motif (`*.mkv`) |
| `c` / `m` | copier / déplacer vers l'autre panneau |
| `d` / `D` | corbeille / suppression définitive |
| `r` | renommer, en masse si plusieurs éléments sont cochés |
| `/` | filtrer |
| `u` | annuler |
| `?` | toutes les touches |

## À savoir

- La corbeille reste sur le même disque : l'espace n'est libéré qu'après suppression définitive (`T` ouvre la corbeille, puis `D`).
- Rien n'est écrasé sans demander. Lors d'un déplacement entre disques, un original n'est effacé qu'une fois sa copie complète.
- Quitter interrompt les opérations. Pour une longue copie en SSH, lance `filou` dans `tmux`.
- `u` ne vaut que pour la session en cours, et pas pour les copies, remplacements, fusions ou suppressions définitives.
- Les droits et dates sont conservés, pas les attributs étendus ni les ACL.

## Compiler

    CGO_ENABLED=0 go build -o filou .

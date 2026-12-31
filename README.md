# filou

Gestionnaire de fichiers à deux panneaux pour le terminal Linux, entièrement au clavier.

## Installer

PC ou serveur classique (pour un Raspberry Pi 64 bits ou un NAS ARM, remplace `amd64` par `arm64`) :

    curl -fLo filou https://github.com/mickael-pezzoni/filou/releases/latest/download/filou-linux-amd64
    sudo install -m 755 filou /usr/local/bin/filou

Puis :

    filou [dossier_gauche] [dossier_droit]

## L'essentiel

| Touche | Action |
|---|---|
| flèches, Tab | naviguer, changer de panneau |
| Espace, `a`, `+` | cocher un élément, tout, par motif (`*.mkv`) |
| `v` | voir la sélection, retirer un élément |
| `c` / `m` | copier / déplacer vers l'autre panneau |
| `d` / `D` | corbeille / suppression définitive |
| `r` | renommer, en masse si plusieurs éléments sont cochés |
| `/` | filtrer |
| `u` | annuler |
| `?` | toutes les touches |

## À savoir

- Sans dossier précisé, `filou` s'ouvre dans le dossier courant.
- La sélection est gardée d'un dossier à l'autre et commune aux deux panneaux : coche des fichiers à plusieurs endroits, puis agis une seule fois.
- La corbeille reste sur le même disque : l'espace n'est libéré qu'après suppression définitive (`T` ouvre la corbeille, puis `D`).
- Rien n'est écrasé sans demander. Lors d'un déplacement entre disques, un original n'est effacé qu'une fois sa copie complète.
- Quitter interrompt les opérations. Pour une longue copie en SSH, lance `filou` dans `tmux`.
- `u` ne vaut que pour la session en cours, et pas pour les copies, remplacements, fusions ou suppressions définitives.
- Les droits et dates sont conservés, pas les attributs étendus ni les ACL.

## Compiler

    CGO_ENABLED=0 go build -o filou .

## Publier une version

Crée une version `v0.2.0` depuis la page « Releases » du dépôt, ou :

    git tag v0.2.0 && git push origin v0.2.0

GitHub teste, compile et publie les fichiers sur la page des versions.

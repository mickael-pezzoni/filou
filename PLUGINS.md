# Écrire un plugin

Un plugin est un programme exécutable, dans n'importe quel langage, placé dans `~/.config/filou/plugins/`. `filou` le détecte au démarrage.

`filou` le lance avec un seul argument, le dossier affiché, en y entrant puis toutes les 10 secondes. Le plugin répond sur sa sortie standard par un tableau JSON :

    [{"name": "film.mkv", "badge": "73 %", "color": "yellow", "info": "en téléchargement"}]

| Champ | Rôle |
|---|---|
| `name` | nom de l'élément dans le dossier ; les noms absents sont ignorés |
| `badge` | texte affiché à côté du nom, 10 caractères au plus |
| `color` | `green`, `yellow`, `red` ou `gray` |
| `info` | détail affiché dans les infos (Entrée sur un fichier) |

- Rien à dire : réponds `[]`, ou rien du tout.
- En cas d'erreur, écris une ligne sur la sortie d'erreur et termine avec un code différent de 0 : `filou` l'affiche une fois.
- Au-delà de 8 secondes, le plugin est arrêté.
- Un plugin tourne avec tes droits : n'installe que ceux en qui tu as confiance.

Exemple, qui signale les fichiers vides :

    #!/bin/sh
    cd "$1" || exit 1
    sep='['
    for f in *; do
      [ -f "$f" ] && [ ! -s "$f" ] || continue
      case $f in *[\"\\]*) continue ;; esac
      printf '%s{"name":"%s","badge":"vide","color":"red"}' "$sep" "$f"
      sep=,
    done
    [ "$sep" = '[' ] || echo ']'

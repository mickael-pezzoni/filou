# Écrire un plugin

Un plugin est un programme exécutable, dans n'importe quel langage, placé dans `~/.config/filou/plugins/`. `filou` le détecte au démarrage.

`filou` le lance avec un seul argument, le dossier affiché, en y entrant puis toutes les 2 secondes (réglable, voir le README). Le plugin répond sur sa sortie standard par un tableau JSON :

    [{"name": "film.mkv", "badge": "73 %", "color": "yellow", "info": "en téléchargement"}]

| Champ | Rôle |
|---|---|
| `name` | nom de l'élément dans le dossier ; les noms absents sont ignorés |
| `badge` | texte affiché à côté du nom, 10 caractères au plus |
| `color` | `green`, `yellow`, `red` ou `gray` |
| `info` | détail affiché dans les infos (Entrée sur un fichier) |

- Rien à dire : réponds `[]`, ou rien du tout.
- En cas d'erreur, écris une ligne sur la sortie d'erreur et termine avec un code différent de 0 : `filou` l'affiche une fois, et l'efface dès que le plugin répond de nouveau.
- Au-delà de 20 secondes, le plugin est arrêté. Il l'est aussi si tu quittes le dossier avant sa réponse. Un plugin lent est rappelé moins souvent.
- Un plugin tourne avec tes droits : n'installe que ceux en qui tu as confiance.

## Proposer des actions (facultatif)

La touche `p` ouvre le menu des actions de tous les plugins. Pour y figurer, réponds à deux autres appels :

- `plugin --actions` : la liste des actions.

      [{"id": "vides", "title": "Cocher les fichiers vides"}]

- `plugin --action vides /le/dossier` : l'action a été choisie. `select` donne les noms à cocher, `message` un texte à afficher ; les deux sont facultatifs.

      {"select": ["a.txt", "b.txt"], "message": "Analyse terminée"}

`filou` ajoute ces éléments à la sélection s'ils sont visibles dans la liste. Il ne les supprime ni ne les déplace : c'est à toi d'agir ensuite.

## Exemple

Ce plugin signale les fichiers vides :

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

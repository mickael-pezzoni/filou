# filou

Gestionnaire de fichiers à deux panneaux pour le terminal Linux et macOS, entièrement au clavier.

## Installer

Linux, PC ou serveur classique (pour un Raspberry Pi 64 bits ou un NAS ARM, remplace `amd64` par `arm64`) :

    curl -fLo filou https://github.com/mickael-pezzoni/filou/releases/latest/download/filou-linux-amd64
    sudo install -m 755 filou /usr/local/bin/filou

Mac (pour un Mac Intel, remplace `arm64` par `amd64`), macOS 13 ou plus :

    curl -fLo filou https://github.com/mickael-pezzoni/filou/releases/latest/download/filou-darwin-arm64
    sudo mkdir -p /usr/local/bin && sudo install -m 755 filou /usr/local/bin/filou

Puis :

    filou [dossier_gauche] [dossier_droit]

## Mettre à jour

    filou update

Installe la dernière version de `filou` et des plugins officiels déjà présents, après vérification des fichiers. Lance-la sans `sudo` : le mot de passe est demandé si besoin. Tes réglages, tes propres plugins et ceux que tu compiles toi-même ne sont pas touchés ; un `filou` compilé à la main, lui, est remplacé.

(Pour ouvrir un dossier nommé `update` : `filou ./update`.)

## L'essentiel

| Touche | Action |
|---|---|
| flèches, Tab | naviguer, changer de panneau |
| Espace, `a`, `+` | cocher un élément, tout, par motif (`*.mkv`) |
| `v` | voir la sélection, retirer un élément |
| `c` / `m` | copier / déplacer vers l'autre panneau |
| `d` / `D` | corbeille / suppression définitive |
| `r` | renommer ; si plusieurs éléments sont cochés, avec un masque comme `Episodes {n}` |
| `/` | filtrer |
| `u` | annuler |
| `f` | chercher les fichiers en double |
| `p` | actions des plugins |
| `?` | toutes les touches |

## Renommer en masse

Coche des fichiers puis `r`. L'aperçu se met à jour pendant la saisie, l'extension est conservée.

| Masque | Résultat |
|---|---|
| `Episodes {n}` | Episodes 1, Episodes 2… |
| `S01E{nn}` | S01E01, S01E02… |
| `Partie {n:5}` | Partie 5, Partie 6… |
| `{nn} - {nom}` | 01 - nom actuel… |

L'ordre est celui des noms, dossier par dossier. Une vidéo et ses sous-titres de même nom reçoivent le même numéro. `Ctrl+R` passe à chercher/remplacer, puis aux expressions régulières.

## Fichiers en double

`f` cherche les fichiers identiques dans le dossier affiché et ses sous-dossiers, ou dans les dossiers cochés. `a` coche tous les exemplaires sauf un, puis `d` les met à la corbeille ou `D` les supprime.

- Deux fichiers ne sont dits identiques qu'après lecture complète. Sur de gros fichiers c'est long : `Échap` laisse la recherche continuer pendant que tu utilises `filou`, `x` l'arrête et montre ce qui est déjà trouvé.
- `f` rouvre les derniers résultats tant que tu restes dans les dossiers fouillés, `r` relance la même recherche, `n` en lance une dans le dossier affiché.
- Un exemplaire est toujours gardé, et sa présence est revérifiée juste avant chaque suppression.
- Les fichiers de moins de 1 Mo sont ignorés, et les fichiers cachés aussi, sauf s'ils sont affichés (`.`).
- « lié ailleurs » : le fichier a un autre nom sur le disque (lien physique), le supprimer ne libère rien.

## Dossiers protégés

Quand un dossier est refusé, `filou` propose de continuer avec `sudo`, qui demande le mot de passe lui-même. `S` fait la même chose à tout moment, par exemple après une copie refusée : la sélection est reprise. Le mode administrateur s'affiche en rouge, `q` ramène au mode normal. Il a sa propre corbeille, et les plugins y sont désactivés.

## À savoir

- La taille des dossiers est calculée en arrière-plan (`…` = en cours, `≥` = une partie est illisible). Si ça fait trop travailler un disque lent, `t` la désactive.
- Sans dossier précisé, `filou` s'ouvre dans le dossier courant.
- La sélection est gardée d'un dossier à l'autre et commune aux deux panneaux : coche des fichiers à plusieurs endroits, puis agis une seule fois.
- La corbeille reste sur le même disque : l'espace n'est libéré qu'après suppression définitive (`T` ouvre la corbeille, puis `D`).
- Rien n'est écrasé sans demander. Lors d'un déplacement entre disques, un original n'est effacé qu'une fois sa copie complète.
- Les copies et les déplacements entre disques continuent si tu quittes `filou` ou si la connexion SSH tombe. Rouvre `filou` pour suivre l'avancement, voir le résultat ou interrompre (`x`). Les autres opérations s'arrêtent en quittant.
- Un transfert ne survit pas à l'arrêt de la machine : `filou` le signale à la réouverture. Relance-le en ignorant les doublons pour le terminer.
- Sur les rares serveurs réglés avec `KillUserProcesses=yes` (systemd), la déconnexion arrête aussi l'arrière-plan. `sudo loginctl enable-linger <utilisateur>` l'évite.
- `u` ne vaut que pour la session en cours (ou un déplacement fini en arrière-plan), et pas pour les copies, remplacements, fusions ou suppressions définitives.
- Les droits et dates sont conservés, pas les attributs étendus ni les ACL.

## Sur Mac

- La corbeille de `filou` n'est pas celle du Finder, qui ne la vide donc pas : `T` l'ouvre, `D` supprime définitivement. Elle est dans `~/.local/share/Trash`.
- Si Bureau, Documents ou Téléchargements sont refusés, même avec `sudo`, autorise ton terminal dans Réglages Système > Confidentialité et sécurité > Accès complet au disque.
- Les étiquettes du Finder et autres attributs étendus sont perdus lors d'une copie, ou d'un déplacement vers un autre disque.
- La recherche de doublons ne lit pas les fichiers restés dans iCloud, pour ne pas les télécharger.

## Plugins

`filou` peut afficher des informations venues d'ailleurs grâce à des plugins : des programmes séparés, à déposer dans `~/.config/filou/plugins/`. Sans plugin, rien ne change.

- [Transmission](plugins/transmission/README.md) : indique si chaque torrent est complet, ou son avancement.
- [Écrire un plugin](PLUGINS.md), dans le langage de ton choix.

Les plugins sont mis à jour toutes les 2 secondes. Pour changer ce délai, écris dans `~/.config/filou/reglages`, puis relance `filou` :

    delai_plugins = 5

## Compiler

    CGO_ENABLED=0 go build -o filou .

## Publier une version

Change le numéro dans le fichier `VERSION` et pousse sur `main` : GitHub teste, compile, crée le tag et publie. Si le numéro ne change pas, aucune version n'est publiée.

La version part aussi sur le [store](https://store.pezzoni-mickael.workers.dev). Sa fiche est décrite par `store.json` et `store/presentation.md`, et ses notes, écrites pour les utilisateurs, par `store/notes/<version>.md`.

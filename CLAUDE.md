# filou

Gestionnaire de fichiers à deux panneaux pour le terminal Linux et macOS. Go + Bubble Tea, un seul binaire. Il reste générique : rien de propre à Jellyfin ou à un autre service dans le code.

Ce qui touche à un service précis va dans un plugin : un programme séparé, dans `plugins/<nom>/`, sans import commun avec `filou` (protocole : `PLUGINS.md`).

Ce qui dépend du système va dans `sys_linux.go` et `sys_darwin.go`, pas ailleurs.

## Suivi dans Finish it

Le travail se suit dans le projet **Filou** de Finish it (connecteur MCP de Finish it : `list_projects`, `get_project`, `add_tasks`, `update_task`).

1. Au début, lis les tâches du projet avec `get_project`.
2. Pour chaque sujet, reprends la tâche existante, sinon crée-la. Une tâche = un résultat utile, pas chaque petite étape. Passe-la en `doing` quand tu commences.
3. Si tu ouvres une PR, rattache-la avec `add_prs`. La tâche passe seule en `done` quand ses PR sont mergées et ses sous-tâches finies.
4. Sans PR, passe la tâche en `done` une fois le code sur `main` et, si `VERSION` a changé, la version publiée.
5. Mets dans `notes` ce qui reste ou bloque, et ajoute en `todo` les suites repérées.
6. Ne supprime rien dans Finish it sans demande explicite.

Si le connecteur n'est pas disponible, dis-le et continue le travail.

## Commandes

- Tester : `go vet ./... && go test ./...`
- Vérifier la version macOS depuis Linux : `GOOS=darwin go vet ./...` (la CI la teste sur un vrai Mac, à chaque PR)
- Compiler : `CGO_ENABLED=0 go build -o filou .`
- Publier : changer `VERSION` et pousser sur `main`, la CI fait le reste. Ne crée pas de tag à la main. Ajoute `store/notes/<version>.md` : une ou deux phrases pour les utilisateurs, affichées sur le store.

## Messages de commit

Tous les commits suivent [Conventional Commits](https://www.conventionalcommits.org/fr/v1.0.0/) : `type(portée): description`. Le titre d'une PR aussi, car il devient le message du commit quand elle est fusionnée en squash.

- Types : `feat` (nouveauté), `fix` (correction), `docs`, `refactor`, `perf`, `test`, `style`, `build`, `ci`, `chore`, `revert`.
- Portée facultative, en minuscules : `plugins`, `doublons`, `update`, `store`…
- Description en français, à l'infinitif, sans majuscule au début ni point final.
- Changement incompatible : `!` avant les deux-points, et un pied de page `BREAKING CHANGE: <explication>`.
- Un commit = un seul type de changement. Sinon, sépare-le.

Exemples : `feat(doublons): chercher les fichiers en double`, `fix(plugins): effacer le message d'erreur après une mise à jour`.

Quand tu publies, `VERSION` suit les commits depuis la dernière version : `fix` seul → correctif (0.11.0 → 0.11.1), `feat` ou changement incompatible → mineure (0.11.0 → 0.12.0) tant que filou est en 0.x.

## Avant tout merge

Avant de fusionner sur `main`, ou d'y pousser directement :

1. Fais une revue de code de toutes les modifications (`/code-review`, ou une relecture complète du diff).
2. Corrige les problèmes trouvés, puis relance les tests.
3. Ne fusionne qu'une fois la revue sans problème restant. Dis à Micka ce que tu as choisi de ne pas corriger, et pourquoi.

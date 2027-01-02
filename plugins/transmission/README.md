# Plugin Transmission

Affiche à côté de chaque torrent `complet` ou son avancement (`73 %`), y compris fichier par fichier dans le dossier d'un torrent. Rouge : en pause ou en erreur.

`orphelin` signale ce qui se trouve dans un dossier de téléchargement mais n'appartient plus à aucun torrent. Cela ne dit pas si le fichier sert ailleurs (Jellyfin, par exemple). Dans le doute, rien n'est signalé : fichier caché, même nom qu'un torrent situé ailleurs, ou liste de torrents vide.

Dans `filou`, `p` puis « Cocher les orphelins » les ajoute à la sélection du dossier affiché.

## Installer

Sur la machine où tourne `filou` (remplace `amd64` par `arm64` si besoin, et `linux` par `darwin` sur un Mac) :

    mkdir -p ~/.config/filou/plugins && cd ~/.config/filou/plugins
    curl -fLo transmission https://github.com/mickael-pezzoni/filou/releases/latest/download/filou-plugin-transmission-linux-amd64
    chmod +x transmission
    ./transmission --init

`--init` cherche le container Transmission avec `docker` et écrit `~/.config/filou/transmission.conf`. Vérifie ensuite :

    ./transmission

Cette commande affiche le nombre de torrents et signale les dossiers introuvables.

Ensuite, `filou update` met à jour ce plugin en même temps que `filou`.

## Configuration

    url = http://localhost:9091
    user =
    password =
    volume = /srv/media/downloads:/downloads

`volume` s'écrit comme dans docker-compose (dossier du serveur, puis dossier du container) et peut être répété. Il permet de retrouver sur le serveur les fichiers que Transmission voit dans son container.

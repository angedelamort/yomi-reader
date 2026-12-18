# yomi-rm : lecteur manga/manhwa pour reMarkable 1

Notes de conception pour un client e-ink de yomi sur reMarkable 1 (rM1).
Légende : **[vérifié]** = confirmé par une source (voir Références), **[à vérifier]** = de mémoire ou supposé, à valider sur l'appareil.

## 1. Objectif

- Lire les mangas et manhwa verticaux de yomi sur une rM1, avec une app native écrite en Go.
- Phase 1 : réseau local (Wi-Fi maison), connexion directe à l'API de yomi.
- Phase 2 : accès hors de la maison par Tailscale.

## 2. Contexte

### Existant

- **yomi** : application maison en Go, avec une API organisée par séries → chapitres → pages. Elle s'appuie sur Suwayomi.
- Contenu : mangas (pages, lecture droite-gauche) et manhwa verticaux (longues bandes, en couleur).
- Routes actuelles de l'API : **à compléter ici** (chemins, format JSON, auth éventuelle).

### reMarkable 1

- Fin des mises à jour : la version 3.30 est la dernière. L'OS ne changera plus, donc rien de ce qu'on installe ne sera écrasé par une mise à jour. **[vérifié]**
- Accès root par SSH d'origine, sans jailbreak. En USB : `ssh root@10.11.99.1`. Mot de passe affiché dans Réglages → Aide → Copyrights et licences. **[vérifié]**
- Matériel : SoC i.MX6 SoloLite (ARMv7, nom de code `zero-gravitas`) **[vérifié]** ; environ 1 GHz, 512 Mo de RAM, écran 10,3 po 1404 × 1872 en 16 niveaux de gris, Wi-Fi seulement **[à vérifier]**.
- Trois boutons physiques sous l'écran : gauche, centre (home), droite. **[vérifié]**
- L'interface d'origine est le processus `xochitl` (service systemd). **[vérifié]**

## 3. Architecture

```
rM1 (yomi-rm, Go)  ──HTTP──►  yomi (Go, API)  ──►  Suwayomi
   affiche, cache                prépare les écrans e-ink
```

Principe : **la tablette ne défile jamais et ne traite pas d'images lourdes**. yomi transforme chaque chapitre en une liste d'« écrans » de 1404 × 1872 en niveaux de gris. Le client demande l'écran N et l'affiche. Manga et manhwa passent par le même client.

Raisons :

- Le défilement continu est mauvais sur e-ink (rafraîchissement lent, images fantômes).
- Le processeur de la rM1 est lent ; le redimensionnement et le découpage coûtent cher. Le serveur les fait une fois et met le résultat en cache.

## 4. Phases

### Phase 1 : réseau local

1. yomi : endpoints `/eink/...` et pipeline de préparation des écrans (section 5 et 6).
2. yomi-rm : framebuffer + rafraîchissement e-ink, affichage d'une image de test.
3. yomi-rm : lecture des boutons et du tactile.
4. yomi-rm : lecteur (écran suivant/précédent, préchargement, cache disque).
5. yomi-rm : vues séries et chapitres, sauvegarde de la progression.
6. Lancement propre (arrêt/redémarrage de `xochitl`, service ou lanceur).

### Phase 2 : Tailscale

Voir section 9. Rien à changer dans l'architecture : seulement l'adresse du serveur et un proxy HTTP côté client.

### Plus tard (idées)

- Couvertures en vignettes dans la liste des séries.
- Téléchargement d'un chapitre complet pour lecture hors ligne.
- Mise en veille automatique (normalement gérée par `xochitl`).

## 5. API e-ink à ajouter dans yomi (proposition)

À adapter aux routes existantes. L'important est le contrat « liste d'écrans ».

| Route | Réponse |
|---|---|
| `GET /eink/series` | liste : id, titre, format (`manga` ou `webtoon`) |
| `GET /eink/series/{id}/chapters` | liste : id, numéro, titre, lu ou non, dernier écran lu |
| `GET /eink/chapters/{id}/screens` | `{ "count": N }` (déclenche la préparation si besoin) |
| `GET /eink/chapters/{id}/screens/{n}` | image de l'écran n, prête à afficher |
| `PUT /eink/chapters/{id}/progress` | enregistre `{ "screen": n }` |

Détails :

- Les écrans générés sont mis en cache sur disque côté serveur (clé : chapitre + version du pipeline).
- Format d'image : commencer simple avec JPEG ou PNG en niveaux de gris 8 bits (décodage dans la bibliothèque standard de Go). **Mesurer le temps de décodage sur la tablette.** Si c'est trop lent, option : gris brut 8 bits compressé gzip, que le client n'a qu'à recopier dans le framebuffer.
- Le format d'une série (`manga`/`webtoon`) peut être un champ configuré, avec une heuristique de repli : hauteur/largeur d'une page > 3 ⇒ webtoon.

## 6. Pipeline de préparation des écrans (yomi, serveur)

Constantes : `W = 1404`, `H = 1872`.

### Manga

- Une page = un écran. Redimensionner pour tenir dans W × H en gardant les proportions, centrer, marges blanches.
- Double page (largeur > hauteur) : couper en deux moitiés, **moitié droite d'abord** (sens de lecture droite-gauche, configurable par série).
- Conversion en gris. Pas de tramage pour le trait (reste net) ; léger ajustement gamma/contraste si nécessaire.

### Manhwa vertical

1. Décoder les images du chapitre dans l'ordre et les redimensionner à la largeur W.
2. Les traiter comme une seule bande continue (idéalement en flux, sans charger tout le chapitre en mémoire).
3. Découper en écrans :
   - position cible = début + H ;
   - chercher, dans une fenêtre d'environ 500 px au-dessus de la cible, une **rangée uniforme** (écart max-min des pixels sous un seuil) : c'est l'espace entre deux cases, blanc ou noir ;
   - s'il y en a plusieurs, prendre le milieu de la plus longue zone uniforme ;
   - s'il n'y en a aucune, couper à la cible avec un chevauchement d'environ 100 px sur l'écran suivant.
4. Les longues zones vides (fréquentes en webtoon) sont réduites à une hauteur fixe, par exemple 80 px.
5. Un écran plus court que H est aligné en haut et complété avec la couleur de fond.
6. Couleur → gris avec rehaussement du contraste, sinon le rendu est terne. Option : quantification à 16 niveaux avec tramage Floyd-Steinberg pour les dégradés.

Bibliothèque utile : `golang.org/x/image/draw` pour la mise à l'échelle de qualité (CatmullRom).

## 7. Client tablette (yomi-rm, Go)

### Compilation et déploiement

Installer sous `/home` (partition ~6 Go), pas sur la rootfs (~228 Mo). Convention remux : `~/apps`.

```sh
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -ldflags="-s -w" -o dist/yomi-rm ./cmd/yomi-rm
ssh root@10.11.99.1 "mkdir -p /home/root/apps /home/root/.config/yomi-rm /home/root/.cache/yomi-rm"
scp dist/yomi-rm root@10.11.99.1:/home/root/apps/yomi-rm
ssh root@10.11.99.1 "chmod +x /home/root/apps/yomi-rm"
```

Chemins sur la tablette :

| Chemin | Rôle |
|---|---|
| `/home/root/apps/yomi-rm` | binaire |
| `/home/root/.config/yomi-rm/config.json` | config |
| `/home/root/.cache/yomi-rm/` | cache d'écrans |

Binaire statique, aucun SDK requis. **[vérifié : d'autres outils Go pour rM se compilent ainsi]**

### Structure proposée

```
cmd/yomi-rm/main.go
internal/fb/       framebuffer : mmap + ioctl de rafraîchissement
internal/input/    evdev : boutons et tactile, détection par nom
internal/api/      client HTTP de yomi
internal/cache/    cache disque + préchargement
internal/ui/       vues : séries, chapitres, lecteur
internal/config/   adresse du serveur, proxy (phase 2)
```

Dépendances : `golang.org/x/sys/unix` (mmap, ioctl), `golang.org/x/image` (polices, mise à l'échelle).

### Framebuffer

- Périphérique : `/dev/fb0`. On écrit les pixels, puis on demande un rafraîchissement par ioctl. **[vérifié]**
- ioctl de rafraîchissement : `0x4048462e` (`0x40480000 | 0x462e`, MXCFB_SEND_UPDATE). **[vérifié]**
- Format : 16 bits RGB565, 1404 × 1872, largeur virtuelle possiblement 1408. **[à vérifier]** Ne rien coder en dur : lire `FBIOGET_VSCREENINFO` et `FBIOGET_FSCREENINFO` (xres, yres, bits_per_pixel, line_length).
- Gris 8 bits → RGB565 : `r = g>>3`, `v = g>>2`, `b = g>>3`, pixel = `r<<11 | v<<5 | b`, little-endian.

Structure passée à l'ioctl (72 octets = 0x48, ce qui concorde avec la taille encodée dans le numéro d'ioctl) **[à vérifier contre libremarkable]** :

```go
const mxcfbSendUpdate = 0x4048462e

type mxcfbRect struct{ Top, Left, Width, Height uint32 }

type mxcfbAltBufferData struct {
	PhysAddr        uint32
	Width, Height   uint32
	AltUpdateRegion mxcfbRect
}

type mxcfbUpdateData struct {
	UpdateRegion  mxcfbRect
	WaveformMode  uint32 // DU=1 (rapide, noir/blanc), GC16=2 (16 gris, qualité), GC16_FAST=3
	UpdateMode    uint32 // PARTIAL=0, FULL=1 (flash complet)
	UpdateMarker  uint32
	Temp          int32  // 0x0018 = mode « dessin » reMarkable
	Flags         uint32
	DitherMode    int32
	QuantBit      int32
	AltBufferData mxcfbAltBufferData
}
```

Stratégie de rafraîchissement :

- Changement d'écran en lecture : GC16. Rafraîchissement complet (FULL) tous les N écrans pour effacer les images fantômes, partiel entre-temps. N configurable.
- Menus et listes : DU pour la réactivité, GC16 à l'ouverture d'une vue.

### Entrées (evdev)

- Trois périphériques : `Wacom I2C Digitizer` (stylet), `gpio-keys` (boutons), `cyttsp5_mt` (tactile). **[vérifié]**
- **Les numéros `/dev/input/eventN` varient selon les sources** : détecter chaque périphérique par son nom (`EVIOCGNAME` ou `/proc/bus/input/devices`), ne pas coder `event1`/`event2` en dur. **[vérifié]**
- Boutons : `KEY_LEFT` = 105, `KEY_RIGHT` = 106, `KEY_HOME` = 102 ; valeur 1 = appui, 0 = relâchement. **[vérifié]**
- Format d'un événement sur ARM 32 bits : 16 octets (`sec int32`, `usec int32`, `type uint16`, `code uint16`, `value int32`). **[à vérifier]**
- Tactile : multitouch protocole B, `ABS_MT_POSITION_X` = 0x35, `ABS_MT_POSITION_Y` = 0x36, `ABS_MT_TRACKING_ID` = 0x39. Bornes via `EVIOCGABS` (repli rM1 ≈ 767×1023). Miroir X et Y puis échelle vers 1404×1872 (comme KOReader). **[implémenté]**

### Commandes

- Bouton droit : écran suivant. Bouton gauche : écran précédent. (Option pour inverser en manga droite-gauche.)
- Bouton central : retour à la vue précédente.
- Tactile : sélection dans les listes ; en lecture, toucher le tiers droit ou gauche pour tourner.
- Passage automatique au chapitre suivant en fin de chapitre.

### Vues

- **Séries** : liste texte paginée (pas de défilement).
- **Chapitres** : liste paginée, marque lu/non lu, reprise au dernier écran.
- **Lecteur** : plein écran, indicateur discret « écran n / N ».
- Texte : `golang.org/x/image/font/opentype` avec une police embarquée par `go:embed`.

### Cache et préchargement

- Précharger 2 ou 3 écrans d'avance dans une goroutine ; garder l'écran précédent en mémoire.
- Cache disque dans `/home/root/.cache/yomi-rm/`, avec une taille maximale et éviction des plus anciens.
- Avec 512 Mo de RAM, ne garder que quelques écrans décodés en mémoire (un écran RGB565 ≈ 5 Mo).
- Progression envoyée au serveur à chaque changement d'écran (ou toutes les quelques secondes), et gardée localement en cas de coupure réseau.

### Configuration

Fichier : `/home/root/.config/yomi-rm/config.json` (créé au besoin).

L’écran **Settings** dans l’app permet de saisir `server_url`, utilisateur et mot de passe (clavier tactile), puis **Save & connect** réécrit le JSON et reconfigure le client HTTP. Pas besoin d’éditer le fichier à la main pour changer de serveur.

```json
{
  "server_url": "http://192.168.1.10:8098",
  "proxy_url": "",
  "username": "dev",
  "password": ""
}
```

`proxy_url` reste vide en phase 1.

## 8. Lancement sur la tablette

`xochitl` et yomi-rm ne peuvent pas dessiner en même temps. Pour les essais, par SSH :

```sh
systemctl stop xochitl
/home/root/apps/yomi-rm
systemctl start xochitl
```

- yomi-rm doit relancer `xochitl` à la sortie, y compris en cas de plantage (script enveloppe ou service systemd avec `ExecStopPost`).
- Plus tard : un lanceur de la communauté (Toltec : Oxide, remux, draft) permettrait de démarrer l'app depuis la tablette. **Compatibilité de Toltec avec l'OS 3.30 à vérifier avant d'installer.**
- À vérifier quand `xochitl` est arrêté : le Wi-Fi reste-t-il connecté ? Que fait le bouton d'alimentation ? La tablette se met-elle encore en veille ?
- Toujours garder l'accès SSH par USB comme filet de sécurité. Sauvegarder les notes de la tablette avant de commencer.

## 9. Phase 2 : Tailscale

### Côté tablette

- Installation par Toltec/Entware : `opkg install tailscale`. **[vérifié sur rM2 ; à vérifier sur rM1 avec OS 3.30]** Solution de repli : binaires statiques ARM de Tailscale copiés à la main.
- Le noyau reMarkable n'a pas de support TUN (`ls /dev/net/tun` pour confirmer). Tailscale doit tourner en mode userspace. **[vérifié sur rM2 et Paper Pro]**

```sh
tailscaled --tun=userspace-networking \
  --socks5-server=localhost:1055 \
  --outbound-http-proxy-listen=localhost:1055
tailscale up
```

- Conséquence : les connexions **entrantes** vers la tablette marchent directement, mais les connexions **sortantes** de la tablette vers le tailnet doivent passer par le proxy local `localhost:1055`. **[vérifié]**
- Prévoir un service systemd pour `tailscaled`.

### Côté client yomi-rm

```go
proxyURL, _ := url.Parse("http://localhost:1055")
client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}}
```

- `server_url` devient l'adresse `100.x.y.z` de la machine hôte ou son nom MagicDNS (résolu par le proxy).
- Idéal : deux profils (maison/direct, extérieur/proxy), avec essai du direct d'abord puis repli sur le proxy.

### Côté serveur

- Tailscale installé sur la machine qui héberge yomi.
- L'API écoute sur l'interface Tailscale ou sur `0.0.0.0`, pas seulement `127.0.0.1`. Si yomi tourne dans Docker, vérifier la publication du port.
- Ne pas exposer l'API sur Internet ; restreindre par les ACL Tailscale si besoin.

## 10. Liste des points à valider sur l'appareil

- [ ] Résolution, bits par pixel et `line_length` du framebuffer.
- [ ] Structure et constantes de l'ioctl de rafraîchissement (comparer avec libremarkable).
- [ ] Noms et numéros des périphériques d'entrée ; bornes et orientation du tactile.
- [ ] Temps de décodage d'un écran (JPEG, PNG, brut) sur la tablette.
- [ ] Comportement du Wi-Fi, de la veille et du bouton d'alimentation sans `xochitl`.
- [ ] Compatibilité de Toltec et du paquet Tailscale avec l'OS 3.30.
- [ ] Présence ou absence de `/dev/net/tun`.

## 11. Références

- Fin des mises à jour rM1 : https://support.remarkable.com/s/article/About-reMarkable-1
- Guide communautaire (SSH, développement, Toltec) : https://remarkable.guide/
- Toltec : https://github.com/toltec-dev/toltec
- Framebuffer et entrées de la rM1 (ioctl, périphériques) : https://github.com/turbo/RemarkableFramebuffer
- libremarkable (Rust, référence pour les structures et constantes) : https://github.com/canselcik/libremarkable
- Codes des boutons rM1 : https://github.com/maxanthem/toggle-touchscreen-rM1
- Exemple d'outil Go compilé pour rM : https://github.com/Merovius/srvfb
- Tailscale sur reMarkable (mode userspace + proxy) : https://gist.github.com/bedw8/0b790e331784c9aff56b5d9345132223
- Tailscale via Toltec : https://dcreager.net/linux/tailscale-remarkable/
- Documentation développeur officielle : https://developer.remarkable.com/documentation
- Suwayomi-Server : https://github.com/Suwayomi/Suwayomi-Server

#!/bin/sh
# Installa LeDueVie in /usr/local/bin e gli dà il permesso CAP_NET_RAW, che
# serve per legare ogni connessione a un'interfaccia (SO_BINDTODEVICE).
set -e
DIR="$(cd "$(dirname "$0")" && pwd)"
sudo install -m 755 "$DIR/leduevie" /usr/local/bin/leduevie
sudo setcap cap_net_raw+ep /usr/local/bin/leduevie
mkdir -p "$HOME/.local/share/applications"
cp "$DIR/leduevie.desktop" "$HOME/.local/share/applications/"
echo "Fatto. Avvia LeDueVie dal menu delle applicazioni o scrivi: leduevie"

#!/bin/sh
# Electronics and CAD add-on: KiCad (kicad-cli) and FreeCAD (freecadcmd).
# Runs as root while the image is built; this folder is at /opt/kennel-addons/cad.
set -eu
here=/opt/kennel-addons/cad

# kicad-cli is only in the backports kicad package. Its hwloc plugin must come
# from backports too, or apt mixes libhwloc15 versions and gives up.
echo "deb http://deb.debian.org/debian bookworm-backports main" > /etc/apt/sources.list.d/kennel-backports.list
apt-get update
apt-get install -y --no-install-recommends -t bookworm-backports kicad libhwloc-plugins
apt-get install -y --no-install-recommends freecad freecad-python3
rm -rf /var/lib/apt/lists/*

chmod 755 "$here"/bin/*
for f in "$here"/bin/*; do
	b=$(basename "$f")
	ln -sf "$f" /usr/local/bin/"$b"
	# the name from before Kennel was renamed (it was Unire), for conversations that still use it
	case "$b" in kennel-*) ln -sf "$f" /usr/local/bin/"unire-${b#kennel-}" ;; esac
done

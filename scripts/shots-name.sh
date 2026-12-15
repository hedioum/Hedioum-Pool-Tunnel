#!/bin/bash
# Gives the pictures that tests took along the way (real windows, menus, installer pages)
# the documentation's names: PREFIX-LANG-THEME-NN-SCREEN.png, numbered from 90 so they
# follow the made-up screens. Files already named PREFIX-… are left as they are.
# Usage: shots-name.sh DIR PREFIX
set -euo pipefail
DIR=$1 PREFIX=$2
[ -d "$DIR" ] || exit 0
n=90
for f in "$DIR"/*.png; do
	[ -e "$f" ] || continue
	base=$(basename "$f" .png)
	case $base in "$PREFIX"-*) continue ;; esac
	lang=en theme=light
	case -$base- in *-fa-*) lang=fa ;; esac
	case -$base- in *-dark-*) theme=dark ;; esac
	screen=$(echo "$base" | tr 'A-Z_ .:/' 'a-z-----' | sed -E 's/(^|-)(fa|en|light|dark)(-|$)/\1/g; s/^[0-9]+-//; s/--+/-/g; s/^-|-$//g')
	mv -n "$f" "$DIR/$PREFIX-$lang-$theme-$n-${screen:-picture}.png"
	n=$((n + 1))
done

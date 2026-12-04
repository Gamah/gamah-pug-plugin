#!/bin/sh
# build-meshes.sh GPP_MESH CS2_ROOT OUT: a <map>.mesh for every map the server has, official and
# workshop, each with its gpp-mesh log beside it. A map vpk with no world physics is skipped.
set -u
mesh=$1 root=$2 out=$3
mkdir -p "$out"
for v in "$root"/game/csgo/maps/*.vpk "$root"/steamapps/workshop/content/730/*/*.vpk; do
	case $v in *_vanity.vpk | *_[0-9][0-9][0-9].vpk) continue ;; esac
	log=$out/$(basename "$v" .vpk).log
	"$mesh" -vpk "$v" -dir "$out" 2>"$log" && tail -1 "$log" || echo "skipped $v: $(tail -1 "$log")"
done

#!/bin/sh
# Fetches the APKINDEX and the apk files the trusted base image
# provisioning installs offline into the host cache directory.
set -eu

here=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
dst=${1:-"$here/.apk-cache"}
base=https://dl-cdn.alpinelinux.org/alpine/v3.23/main/x86_64

mkdir -p "$dst"

curl --fail --silent --show-error --retry 2 --max-time 60 \
	-o "$dst/APKINDEX.tar.gz" "$base/APKINDEX.tar.gz"

index="$dst/.APKINDEX.$$"
trap 'rm -f "$index"' EXIT INT TERM
tar -xzOf "$dst/APKINDEX.tar.gz" APKINDEX | awk -v roots="iptables libcap libcap-ng libxtables libmnl libnftnl jansson libnfnetlink" '
	/^P:/ { name = substr($0, 3) }
	/^V:/ { ver[name] = substr($0, 3) }
	/^D:/ { dep[name] = substr($0, 3) }
	END {
		nr = split(roots, rt, " ")
		for (i = 1; i <= nr; i++) queue[++qt] = rt[i]
		while (qh <= qt) {
			n = queue[qh++]
			if (!(n in ver) || n in seen) continue
			seen[n] = 1
			if (!(n in dep)) continue
			m = split(dep[n], ds, " ")
			for (i = 1; i <= m; i++) {
				d = ds[i]
				sub(/^!/, "", d)
				if (d ~ /[:\/]/) continue
				pin = ""
				p = index(d, "=")
				if (p > 0) { pin = substr(d, p + 1); d = substr(d, 1, p - 1) }
				if (d == "") continue
				pinof[d] = pin
				if (!(d in seen)) queue[++qt] = d
			}
		}
		for (n in seen)
			print n " " ((n in pinof && pinof[n] != "") ? pinof[n] : ver[n])
	}' > "$index"

total=0
present=0
while read -r name version; do
	total=$((total + 1))
	file="$name-$version.apk"
	if [ -f "$dst/$file" ]; then
		present=$((present + 1))
		continue
	fi
	if ! curl --fail --silent --show-error --retry 2 --max-time 60 \
		-o "$dst/$file" "$base/$file"; then
		echo "download failed: $name" >&2
		exit 1
	fi
	present=$((present + 1))
done < "$index"

echo "apk cache: $total packages resolved, $present present in $dst"

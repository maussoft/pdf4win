#!/bin/bash
#
# go install github.com/tc-hib/go-winres@latest
# sudo apt install jq wixl msitools gh
# go install github.com/mevdschee/simplysign-go/cmd/ssctl@latest
#
# Code signing uses ssctl (github.com/mevdschee/simplysign-go) with the Certum
# certificate of Maussoft B.V., whose key stays in the Certum cloud
# (SimplySign). Run "ssctl login" first, with a token from the SimplySign
# mobile app. ssctl adds the intermediate CA and a Certum timestamp by itself,
# and needs neither SimplySign Desktop nor its PKCS#11 library.
#
# Releases a new version of pdf4win:
#
#   ./release.sh          # 0.1.0 -> 0.1.1 (build, the default)
#   ./release.sh minor    # 0.1.1 -> 0.2.0
#   ./release.sh major    # 0.2.0 -> 1.0.0
#   ./release.sh msi      # only build the MSI of the current version
#
# The version is file_version in winres/winres.json, as
# "major.minor.build.revision". Windows Installer only compares the first
# three numbers, so every release raises at least the build. The revision
# goes up on every release as well.
#
# The script builds dist/pdf4win-<version>-amd64.msi, the portable
# dist/pdf4win-<version>-amd64.exe (the same exe the MSI installs), the
# portable dist/pdf4win-<version>-arm64.exe (wixl cannot build an arm64 MSI;
# Windows 11 on ARM runs the amd64 one emulated) and dist/SHA256SUMS, commits
# and pushes the version bump and creates the GitHub release v<version> with
# those four files. With
# "msi" it stops after building: nothing is changed, committed or published,
# which is for trying the installer.
set -e
cd "$(dirname "$0")"

part=${1:-build}
case $part in major | minor | build | msi) ;; *)
	echo "usage: $0 [major|minor|build|msi]" >&2
	exit 1
	;;
esac
if [ $part != msi ] && [ -n "$(git status --porcelain)" ]; then
	echo "working tree not clean, commit first" >&2
	exit 1
fi

# Code signing, required for a release, optional for "msi".
signing=1
if ! command -v ssctl >/dev/null || ! ssctl info >/dev/null; then
	[ $part = msi ] || {
		echo "cannot sign: install ssctl and run \"ssctl login\", see the top of $0" >&2
		exit 1
	}
	echo "warning: building unsigned, ssctl not found or not logged in" >&2
	signing=
fi
sign() {
	[ -n "$signing" ] || return 0
	ssctl sign --name pdf4win --url https://github.com/mevdschee/pdf4win "$1"
}

# Bump the version.
json=winres/winres.json
ver=$(jq -r '.RT_VERSION["#1"]["0000"].fixed.file_version' $json)
IFS=. read -r major minor build revision <<<"$ver"
case $part in
major) major=$((major + 1)) minor=0 build=0 ;;
minor) minor=$((minor + 1)) build=0 ;;
build) build=$((build + 1)) ;;
esac
[ $part = msi ] || revision=$((revision + 1))
version=$major.$minor.$build
if [ $part != msi ]; then
	jq --arg v "$version" --arg fv "$version.$revision" '
	  .RT_VERSION["#1"]["0000"].fixed.file_version = $fv |
	  .RT_VERSION["#1"]["0000"].fixed.product_version = $fv |
	  .RT_VERSION["#1"]["0000"].info["0409"].FileVersion = $v |
	  .RT_VERSION["#1"]["0000"].info["0409"].ProductVersion = $v
	' $json >$json.tmp && mv $json.tmp $json
	echo "Releasing pdf4win $version (revision $revision)"
fi

# Check the licenses of everything that is compiled in: only MIT, BSD and
# Apache-2.0 are allowed. The same run writes the notices file, which is
# embedded in the exe (Help, Third-party notices) and installed next to it.
# It is committed, so a release with other dependencies than the committed
# file lists has to commit the new file first.
notices=internal/notices/THIRD-PARTY-NOTICES.txt
go run ./tools/licenses -o $notices
if [ $part != msi ] && [ -n "$(git status --porcelain $notices)" ]; then
	git checkout -q $json
	echo "$notices changed, commit it first" >&2
	exit 1
fi

# Build the exe: icon, manifest and version info (cmd/pdf4win/rsrc_windows_amd64.syso,
# not committed) and the version, which the About window shows.
~/go/bin/go-winres make --arch amd64,arm64 --out cmd/pdf4win/rsrc
go test ./...
GOOS=windows go vet ./...
rm -rf dist && mkdir dist
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-H windowsgui -s -w -X main.version=$version" -o dist/pdf4win.exe ./cmd/pdf4win
arm=dist/pdf4win-$version-arm64.exe
GOOS=windows GOARCH=arm64 go build -trimpath -ldflags="-H windowsgui -s -w -X main.version=$version" -o $arm ./cmd/pdf4win
# Sign the exes before the MSI is built, so the MSI installs the signed exe.
sign dist/pdf4win.exe
sign $arm

# Build the MSI.
msi=dist/pdf4win-$version-amd64.msi
go run ./tools/mkico dist/pdf4win.ico winres/icon.png winres/icon48.png winres/icon32.png winres/icon16.png
wixl -a x64 -D Version="$version" -D FileVersion="$version.$revision" \
	-D ExePath=dist/pdf4win.exe -D IconPath=dist/pdf4win.ico \
	-D NoticesPath=$notices -D LicensePath=LICENSE \
	-o $msi installer/pdf4win.wxs

# wixl removes the old version right after InstallValidate, outside the
# installation transaction: if the new install then fails, nothing is left.
# Move RemoveExistingProducts after InstallInitialize, so a failed upgrade
# rolls back to the old version (WiX: Schedule="afterInstallInitialize").
msiinfo export $msi InstallExecuteSequence >dist/seq.idt
sed -i 's/^RemoveExistingProducts\t\t1401\r\?$/RemoveExistingProducts\t\t1501\r/' dist/seq.idt
grep -q $'^RemoveExistingProducts\t\t1501\r$' dist/seq.idt
msibuild $msi -i dist/seq.idt
rm dist/seq.idt
# The exe must be versioned in the File table, see installer/pdf4win.wxs.
msiinfo export $msi File | grep -q $'\t'"$version.$revision"$'\t'
# Sign the MSI last, any change to it after this breaks the signature.
sign $msi

# The portable amd64 exe and the checksums.
exe=dist/pdf4win-$version-amd64.exe
cp dist/pdf4win.exe $exe
(cd dist && sha256sum "$(basename $msi)" "$(basename $exe)" "$(basename $arm)" >SHA256SUMS)
ls -l $msi $exe $arm
cat dist/SHA256SUMS
[ $part != msi ] || exit 0

# Commit, push and publish.
git commit -q -m "Release v$version" $json
git push
gh release create v$version --title v$version $msi $exe $arm dist/SHA256SUMS

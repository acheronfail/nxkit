#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
go_dir="$(cd "${script_dir}/.." && pwd)"
cd "$go_dir"
source "${script_dir}/package-common.sh"

nxkit_package_setup

arch="$(go env GOARCH)"
platform="macos"
binary="$(nxkit_binary_name "$platform" "$arch")"
version="$(nxkit_package_version)"
build_version="$(nxkit_build_version)"
export MACOSX_DEPLOYMENT_TARGET=15.0

nxkit_build_binary "$binary"

app_dir="dist/NXKit.app"
app_binary="${app_dir}/Contents/MacOS/${binary}"
frameworks_dir="${app_dir}/Contents/Frameworks"
plist="${app_dir}/Contents/Info.plist"
resources_dir="${app_dir}/Contents/Resources"
icon_source="resources/nxkit-icon-subtle.png"
icon_source_256="resources/nxkit-icon-subtle-256.png"
icon_source_svg="resources/nxkit-icon-subtle.svg"
icon_source_icns="resources/NXKit.icns"

rm -rf "$app_dir"
mkdir -p "${app_dir}/Contents/MacOS" "$frameworks_dir" "$resources_dir"
cp "dist/${binary}" "$app_binary"
chmod +x "$app_binary"

usb_install_name="$(otool -L "$app_binary" | awk '$1 ~ /\/libusb-1\.0(\.[0-9]+)*\.dylib$/ { print $1 }')"
if [[ -z "$usb_install_name" ]]; then
  echo "Could not find the libusb dependency in ${binary}" >&2
  exit 1
fi
usb_filename="$(basename "$usb_install_name")"
usb_bundle_path="${frameworks_dir}/${usb_filename}"
cp "$(pkg-config --variable=libdir libusb-1.0)/${usb_filename}" "$usb_bundle_path"
chmod u+w "$usb_bundle_path"
install_name_tool -id "@rpath/${usb_filename}" "$usb_bundle_path"
install_name_tool -change "$usb_install_name" "@executable_path/../Frameworks/${usb_filename}" "$app_binary"

for mach_o in "$app_binary" "$usb_bundle_path"; do
  if ! vtool -show-build "$mach_o" | awk -v target="$MACOSX_DEPLOYMENT_TARGET" '
    function version(value, components) {
      split(value, components, ".")
      return components[1] * 1000000 + components[2] * 1000 + components[3]
    }
    $1 == "cmd" { command = $2 }
    $1 == "minos" || (command == "LC_VERSION_MIN_MACOSX" && $1 == "version") {
      supported = version($2) <= version(target)
    }
    END { exit !supported }
  '; then
    echo "${mach_o} does not support macOS ${MACOSX_DEPLOYMENT_TARGET}" >&2
    exit 1
  fi
done

cp "$(pkg-config --variable=prefix libusb-1.0)/COPYING" "${resources_dir}/libusb-COPYING.txt"
printf 'libusb %s\nSource: https://github.com/libusb/libusb/releases/tag/v%s\n' \
  "$(pkg-config --modversion libusb-1.0)" "$(pkg-config --modversion libusb-1.0)" > "${resources_dir}/libusb.txt"

cp "$icon_source" "${resources_dir}/nxkit-icon-subtle.png"
cp "$icon_source_256" "${resources_dir}/nxkit-icon-subtle-256.png"
cp "$icon_source_svg" "${resources_dir}/nxkit-icon-subtle.svg"
cp "$icon_source_icns" "${resources_dir}/NXKit.icns"

plutil -create xml1 "$plist"
/usr/libexec/PlistBuddy -c "Add :CFBundleName string NXKit" "$plist"
/usr/libexec/PlistBuddy -c "Add :CFBundleDisplayName string NXKit" "$plist"
/usr/libexec/PlistBuddy -c "Add :CFBundleExecutable string ${binary}" "$plist"
/usr/libexec/PlistBuddy -c "Add :CFBundleIconFile string NXKit.icns" "$plist"
/usr/libexec/PlistBuddy -c "Add :CFBundleIdentifier string fail.acheron.nxkit" "$plist"
/usr/libexec/PlistBuddy -c "Add :CFBundlePackageType string APPL" "$plist"
/usr/libexec/PlistBuddy -c "Add :CFBundleShortVersionString string ${version}" "$plist"
/usr/libexec/PlistBuddy -c "Add :CFBundleVersion string ${build_version}" "$plist"
/usr/libexec/PlistBuddy -c "Add :LSApplicationCategoryType string public.app-category.utilities" "$plist"
/usr/libexec/PlistBuddy -c "Add :LSMinimumSystemVersion string ${MACOSX_DEPLOYMENT_TARGET}" "$plist"
/usr/libexec/PlistBuddy -c "Add :NSHighResolutionCapable bool true" "$plist"

/usr/libexec/PlistBuddy -c "Add :NSLocalNetworkUsageDescription string Discover and pair with your Switch on the local network." "$plist"
/usr/libexec/PlistBuddy -c "Add :NSBonjourServices array" "$plist"
/usr/libexec/PlistBuddy -c "Add :NSBonjourServices:0 string _nxkit._tcp" "$plist"

codesign --force --sign - "$usb_bundle_path"
codesign --force --sign - "$app_dir"
codesign --verify --deep --strict "$app_dir"

tar -czf "dist/NXKit-${platform}-${arch}.app.tar.gz" -C dist NXKit.app
echo "Packaged dist/NXKit-${platform}-${arch}.app.tar.gz"

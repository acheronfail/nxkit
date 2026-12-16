This is the new Golang implementation of NXKit.

## Credits

Could not have written the FAT driver without:

- [the wonderful FatFs](https://elm-chan.org/fsw/ff/)
- [go-diskfs](https://github.com/diskfs/go-diskfs)

And also the XTSN code is ported from my NodeJS implementation, which I couldn't have done without:

- <https://github.com/DacoTaco/YASDU/blob/master/R.N.D/xts_crypto.cpp>
- <https://github.com/luigoalma/haccrypto/blob/master/haccrypto/_crypto.cpp>
- <https://github.com/eliboa/NxNandManager/blob/master/NxNandManager/NxCrypto.cpp>
- <https://github.com/ihaveamac/ninfs/blob/main/ninfs/mount/nandhac.py>
- <https://gitlab.com/roothorick/busehac>
- <https://github.com/ihaveamac/switchfs>

## Desktop updates

Packaged stable builds with an update public key check GitHub Releases at startup at most once a day. Settings has an opt-out and a manual check. Installing always requires confirmation. Keep the release names and unpack NXKit in its own writable directory. A Mac app can live in Applications. The Switch companion still has its own update action.

### One-time signing setup

Run this from the `go` directory on a trusted machine.

```sh
go run ./cmd/signrelease keygen "$HOME/nxkit-update.seed"
```

Store the printed public key value as the GitHub Actions repository variable `NXKIT_UPDATE_PUBLIC_KEY`. Store the contents of the private file as the Actions secret `NXKIT_UPDATE_SIGNING_SEED`. Keep a secure backup of the seed outside the repository. Existing clients trust this key. Changing it without a transition release requires users to update manually.

Tags such as `v1.2.3` build all four packages, sign the exact bytes of `update.json` with Ed25519, and publish it and the binary `update.json.sig` alongside the ZIPs. The release job fails if the keys are missing or mismatched. Only the signing step needs the private seed. The first updater-enabled version must be installed manually.

### Testing and recovery

Run `go test -count=1 ./lib/updater ./gui` on each desktop platform. The updater tests use ephemeral signing keys, a local HTTP server and disposable copies of the test executable. To check a real signed macOS ZIP, set `NXKIT_TEST_MAC_ZIP` to its absolute path. Tagged builds also run that check after notarisation.

NXKit stages files in `.nxkit-update` beside the executable or app bundle. It waits for the replacement window to open before removing the backup. A failed launch restores the previous version. If power loss interrupts replacement, quit all NXKit processes and inspect `.nxkit-update/old` for files to restore before moving the staging directory aside. You can also extract a fresh release into a clean directory. NXKit never requests elevated permissions to update.

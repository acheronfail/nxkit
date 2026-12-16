// Command signrelease generates an update signing key or signs a release directory.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log"
	"os"

	"github.com/acheronfail/nxkit/lib/updater"
)

func main() {
	if len(os.Args) == 3 && os.Args[1] == "keygen" {
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			log.Fatal(err)
		}
		f, err := os.OpenFile(os.Args[2], os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			log.Fatal(err)
		}
		if _, err = fmt.Fprintln(f, base64.StdEncoding.EncodeToString(key.Seed())); err != nil {
			log.Fatal(err)
		}
		if err = f.Close(); err != nil {
			log.Fatal(err)
		}
		fmt.Println("NXKIT_UPDATE_PUBLIC_KEY=" + base64.StdEncoding.EncodeToString(pub))
		return
	}
	if len(os.Args) != 4 || os.Args[1] != "sign" {
		log.Fatal("usage: signrelease keygen PRIVATE_FILE | signrelease sign VERSION ASSET_DIR")
	}
	if err := updater.SignRelease(os.Args[3], os.Args[2], os.Getenv("NXKIT_UPDATE_PUBLIC_KEY"), os.Getenv("NXKIT_UPDATE_SIGNING_SEED")); err != nil {
		log.Fatal(err)
	}
}

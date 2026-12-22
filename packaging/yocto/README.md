# Yocto layer example

Use an OpenEmbedded branch with `UNPACKDIR`, `go-mod.bbclass` and Go 1.26.10 or later. This example packages the binary and embedded UI only. Review third-party license notices in the generated vendor directory for your image.

From a trusted checkout on a connected build host, prepare a **new** recipe directory in a layer already in bblayers.conf. The script exports tracked files from HEAD, records the commit and vendors verified modules outside the repository. No project working files or Go module downloads are needed on the target.

```sh
sh packaging/yocto/prepare.sh /work/meta-local/recipes-multimedia/rtsptoweb
# In the initialized Yocto build environment
bitbake rtsptoweb
```

Add `IMAGE_INSTALL:append = " rtsptoweb"` to the image configuration. Supply a private writable configuration separately and run `/usr/bin/rtsptoweb --config /etc/rtsptoweb/config.json --check` on the target before starting the service. Provision CA certificates for TLS. Recreate the recipe directory on upgrades. Cross-compiling the vendored module checks the Go target only. Validate the recipe with your layer and SDK before deploying.

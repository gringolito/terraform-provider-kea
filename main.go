package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/gringolito/terraform-provider-kea/provider"
)

// version is set by the release build.
var version = "dev"

func main() {
	debug := flag.Bool("debug", false, "set to true to run the provider with support for debuggers like delve")

	flag.Parse()

	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/gringolito/kea",
		Debug:   *debug,
	})
	if err != nil {
		log.Fatal(err)
	}
}

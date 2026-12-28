package main

import (
	"flag"
)

var configDir = flag.String("configdir", "./config", "directory where config files are located")

func main() {
	flag.Parse()
	load_drivers()
	go web_startup()
	select {}
}

// App is a small app for a container. It answers on port 80, or it ends with a
// fault if it gets a word.
package main

import (
	"fmt"
	"net/http"
	"os"
)

func main() {
	if len(os.Args) > 1 {
		fmt.Println("Error: the database is not there")
		os.Exit(1)
	}
	fmt.Println(http.ListenAndServe(":80", http.NotFoundHandler()))
}

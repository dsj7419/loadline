package cli

import (
	"context"
	"errors"
	"io/fs"

	"github.com/dsj7419/loadline/internal/forward"
	"github.com/dsj7419/loadline/internal/serverctl"
	"github.com/dsj7419/loadline/internal/token"
)

// readOptionalToken reads the ingest token stored at path and never creates
// one: a command that only reads the server must make neither a data directory
// nor a token, least of all for a server it may not even own. A missing token
// file is not an error — the token is then nil, and the server's answer decides
// whether this installation can speak to it.
func readOptionalToken(path string) ([]byte, error) {
	tok, err := token.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return tok, err
}

// clientToken reads the token that status and open present to the server at
// client's address, never creating one, and returns it to send. A server that
// refuses the token it reads holds another installation's, so there is nothing
// for this installation to read there; clientToken reports that in the words
// loadline stop uses. A server that takes the token, or gives no clear answer,
// is left to the request that follows.
func clientToken(ctx context.Context, client forward.Client, path string, port int) ([]byte, error) {
	tok, err := readOptionalToken(path)
	if err != nil {
		return nil, err
	}
	client.Token = tok
	if serverctl.AskToken(ctx, client) == serverctl.TokenRefused {
		return nil, notOursError(port)
	}
	return tok, nil
}

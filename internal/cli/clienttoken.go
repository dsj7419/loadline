package cli

import (
	"context"
	"errors"
	"io/fs"

	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverctl"
	"github.com/dsj7419/loadline/internal/token"
)

// readOptionalToken reads the ingest token at path, and gives nil when there is
// none. A server that answers then belongs to another installation, since each
// makes its token before it answers.
func readOptionalToken(path string) ([]byte, error) {
	tok, err := token.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return tok, err
}

// clientToken gives the token to send to the server at client's address, or an
// error when that server refuses it. Without a clear answer, the request that
// follows says what is wrong.
func clientToken(ctx context.Context, client serverclient.Client, path string, port int) ([]byte, error) {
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

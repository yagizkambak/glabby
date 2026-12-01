package gitlab

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// GraphQLError is returned when a GraphQL response carries top-level errors on
// an HTTP 200 response.
type GraphQLError struct {
	Messages []string
}

func (e *GraphQLError) Error() string {
	return "graphql: " + strings.Join(e.Messages, "; ")
}

type gqlRequest struct {
	OperationName string         `json:"operationName,omitempty"`
	Query         string         `json:"query"`
	Variables     map[string]any `json:"variables,omitempty"`
}

type gqlError struct {
	Message string `json:"message"`
}

type gqlResponse struct {
	Data   json.RawMessage `json:"data"`
	Errors []gqlError      `json:"errors"`
}

// graphql runs one query and decodes the "data" object into out.
func (c *client) graphql(ctx context.Context, query string, vars map[string]any, out any) error {
	return c.graphqlRequest(ctx, gqlRequest{Query: query, Variables: vars}, out)
}

func (c *client) graphqlRequest(ctx context.Context, gq gqlRequest, out any) error {
	body, err := json.Marshal(gq)
	if err != nil {
		return err
	}
	req, err := c.newRawRequest(withBodyMode(ctx, modeGraphQL), http.MethodPost, c.baseURL+"/api/graphql", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body) // capped by the transport (ratelimit.MaxBodyBytes)
	if err != nil {
		return err
	}
	var gr gqlResponse
	jsonErr := json.Unmarshal(raw, &gr)
	if resp.StatusCode != http.StatusOK {
		he := &HTTPError{StatusCode: resp.StatusCode, Op: "graphql"}
		if jsonErr == nil {
			he.Message = strings.Join(gqlMessages(gr.Errors), "; ")
		}
		return he
	}
	if len(gr.Errors) > 0 {
		return &GraphQLError{Messages: gqlMessages(gr.Errors)}
	}
	if jsonErr != nil {
		return fmt.Errorf("graphql: invalid response: %w", jsonErr)
	}
	return json.Unmarshal(gr.Data, out)
}

// gqlMessages returns the bounded messages of a response's errors.
func gqlMessages(errs []gqlError) []string {
	msgs := make([]string, len(errs))
	for i, e := range errs {
		msgs[i] = e.Message
	}
	return boundMessages(msgs)
}

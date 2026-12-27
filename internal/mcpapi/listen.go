package mcpapi

import (
	"context"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A subscription stays open, so it ends with its token. A tool call does not:
// ending the request would not stop the tool, only lose its answer.

type (
	requestKey struct{} // the context of the request itself
	tokenKey   struct{} // the context that also ends with the token
)

// listenWhileValid serves next with a request that whileValid does not cancel,
// and keeps the context it does cancel for endListenWithToken.
func listenWhileValid(whileValid func(http.Handler) http.Handler, next http.Handler) http.Handler {
	checked := whileValid(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		open, ok := r.Context().Value(requestKey{}).(context.Context)
		if !ok {
			open = r.Context()
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(open, tokenKey{}, r.Context())))
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checked.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestKey{}, r.Context())))
	})
}

// endListenWithToken cancels a subscription when its token ends. The SDK then
// answers it as a completed one.
func endListenWithToken(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		token, ok := ctx.Value(tokenKey{}).(context.Context)
		if method != "subscriptions/listen" || !ok {
			return next(ctx, method, req)
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(token, cancel)()
		return next(ctx, method, req)
	}
}

package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

// tracerName is the OTel instrumentation scope of the MCP tool spans.
const tracerName = "github.com/claudioed/shipping-and-tracking/internal/adapters/inbound/mcp"

// traceToolCalls is a receiving middleware giving every tools/call one span
// "mcp.tool <name>", including the calls the SDK refuses before a handler runs.
// The tool name is client-chosen, so only a registered one names the span, and
// no error text is recorded: it can quote the arguments.
func traceToolCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		params, ok := req.GetParams().(*mcp.CallToolParamsRaw)
		if method != "tools/call" || !ok || params == nil {
			return next(ctx, method, req)
		}
		name := "unknown"
		if params.Name == toolGetJourney {
			name = toolGetJourney
		}
		ctx, span := otel.Tracer(tracerName).Start(ctx, "mcp.tool "+name)
		defer span.End()
		span.SetAttributes(attribute.String("mcp.tool.name", name))

		res, err := next(ctx, method, req)
		if result, isCall := res.(*mcp.CallToolResult); err != nil || (isCall && result != nil && result.IsError) {
			span.SetStatus(codes.Error, "tool call failed")
		}
		return res, err
	}
}

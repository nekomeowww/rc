/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package telemetry

import (
	"context"
	"net/http"

	"github.com/labstack/echo/v5"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// TraceparentHeader is the canonical HTTP header name for W3C Trace Context.
const TraceparentHeader = "Traceparent"

var w3cTraceContext propagation.TraceContext

// Propagator returns the global OpenTelemetry TextMapPropagator, falling back
// to the standard W3C TraceContext + Baggage propagator when none is registered.
func Propagator() propagation.TextMapPropagator {
	propagator := otel.GetTextMapPropagator()
	if propagator == nil || len(propagator.Fields()) == 0 {
		return NewPropagator()
	}

	return propagator
}

// InjectHTTPHeaders injects trace context from ctx into header using the
// global OpenTelemetry TextMapPropagator (falling back to W3C TraceContext
// when no propagator is registered).
func InjectHTTPHeaders(ctx context.Context, header http.Header) {
	if header == nil {
		return
	}

	Propagator().Inject(ctx, propagation.HeaderCarrier(header))
}

// ExtractHTTPHeaders extracts trace context from header into ctx using the
// global OpenTelemetry TextMapPropagator (falling back to W3C TraceContext
// when no propagator is registered).
func ExtractHTTPHeaders(ctx context.Context, header http.Header) context.Context {
	if header == nil {
		return ctx
	}

	return Propagator().Extract(ctx, propagation.HeaderCarrier(header))
}

// TraceparentFromContext formats the active span context in ctx as a W3C
// traceparent header value. It returns an empty string when ctx has no valid
// span context.
func TraceparentFromContext(ctx context.Context) string {
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() {
		return ""
	}

	carrier := make(http.Header, 1)
	w3cTraceContext.Inject(ctx, propagation.HeaderCarrier(carrier))

	return carrier.Get(TraceparentHeader)
}

// WriteTraceparentHeader writes the active W3C traceparent header onto header
// when ctx contains a valid span context.
func WriteTraceparentHeader(ctx context.Context, header http.Header) {
	if header == nil {
		return
	}

	if tp := TraceparentFromContext(ctx); tp != "" {
		header.Set(TraceparentHeader, tp)
	}
}

// TraceparentResponseMiddleware returns an Echo v5 middleware that writes the
// active W3C traceparent header into HTTP responses when a valid span context
// exists on the request context. Register it after echo-otel middleware so the
// active span is already attached to the request context.
func TraceparentResponseMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			WriteTraceparentHeader(c.Request().Context(), c.Response().Header())
			return next(c)
		}
	}
}

// TraceparentResponseHandler wraps next so HTTP responses include the active
// W3C traceparent header when a valid span context exists on r.Context().
func TraceparentResponseHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteTraceparentHeader(r.Context(), w.Header())
		next.ServeHTTP(w, r)
	})
}

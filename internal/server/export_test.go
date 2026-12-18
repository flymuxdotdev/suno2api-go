package server

import (
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/clientip"
	"github.com/go-kratos/kratos/v3/transport/http"
)

func ExportRequestOriginFilterForTest(ips *clientip.Resolver, cookieSecure bool) http.FilterFunc {
	return requestOriginFilter(ips, cookieSecure)
}

package nord

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

const (
	maxServers               = 16384
	upstreamEndpoint         = "https://api.nordvpn.com/v1/servers?limit="
	upstreamFields           = "&filters[servers_technologies][identifier]=wireguard_udp&fields[station]=1&fields[hostname]=1&fields[load]=1&fields[technologies.metadata]=1&fields[locations.country.name]=1&fields[locations.country.code]=1&fields[locations.country.city.name]=1&fields[groups.identifier]=1"
	upstreamResponseMaxBytes = 64 * 1024 * 1024
)

var upstreamURL = upstreamEndpoint + strconv.Itoa(maxServers) + upstreamFields

var httpClient = &http.Client{
	Timeout: 20 * time.Second,
}

func FetchAndProcess(ctx context.Context) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, upstreamURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create upstream request: %w", err)
	}

	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "NordCache/1.0")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request upstream catalog: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("upstream returned HTTP %d", resp.StatusCode)
	}

	if resp.ContentLength > upstreamResponseMaxBytes {
		return nil, errors.New("upstream response exceeds the configured limit")
	}

	reader := &io.LimitedReader{
		R: resp.Body,
		N: upstreamResponseMaxBytes + 1,
	}
	decoder := jsontext.NewDecoder(reader, json.DefaultOptionsV1(), json.ReportErrorsWithLegacySemantics(false))

	builder, err := decodeServers(decoder)
	if reader.N <= 0 {
		return nil, errors.New("upstream response exceeds the configured limit")
	}
	if err != nil {
		return nil, fmt.Errorf("decode upstream response: %w", err)
	}

	err = decoder.SkipValue()
	if reader.N <= 0 {
		return nil, errors.New("upstream response exceeds the configured limit")
	}
	if err != io.EOF {
		if err == nil {
			return nil, errors.New("upstream response contains trailing JSON")
		}
		return nil, fmt.Errorf("decode upstream response: %w", err)
	}

	return builder.encode()
}

func decodeServers(decoder *jsontext.Decoder) (*catalogBuilder, error) {
	token, err := decoder.ReadToken()
	if err != nil {
		return nil, err
	}
	if token.Kind() != '[' {
		return nil, errors.New("expected a server array")
	}
	builder := newCatalogBuilder(maxServers / 2)
	var row RawServer
	for i := 0; decoder.PeekKind() != ']'; i++ {
		if i == maxServers {
			return nil, errors.New("server count exceeds the requested limit")
		}
		row.reset()
		if err := jsonv2.UnmarshalDecode(decoder, &row); err != nil {
			return nil, err
		}
		if err := builder.add(i, &row); err != nil {
			return nil, err
		}
	}
	_, err = decoder.ReadToken()
	return builder, err
}

func (r *RawServer) reset() {
	clear(r.Locations)
	clear(r.Groups)
	for i := range r.Technologies {
		metadata := r.Technologies[i].Metadata
		clear(metadata)
		r.Technologies[i].Metadata = metadata[:0]
	}
	*r = RawServer{Load: -1, Locations: r.Locations[:0], Groups: r.Groups[:0], Technologies: r.Technologies[:0]}
}

package nord

import (
	"cmp"
	"encoding/base64"
	"encoding/binary"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
)

const (
	maxPackedNumberDelta = math.MaxInt32 >> 7
	maxSafeServerNumber  = 1<<53 - 1
)

func extractNumber(value string) string {
	start := -1
	for index := 0; index < len(value); index++ {
		character := value[index]
		if character >= '0' && character <= '9' {
			if start == -1 {
				start = index
			}
			continue
		}

		if start != -1 {
			return value[start:index]
		}
	}

	if start == -1 {
		return ""
	}

	return value[start:]
}

func normalizeName(value string) string {
	buffer := make([]byte, 0, len(value))
	separatorPending := false

	for index := 0; index < len(value); index++ {
		character := value[index]
		if character >= 'A' && character <= 'Z' {
			character += 'a' - 'A'
		}

		if (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9') {
			if separatorPending && len(buffer) > 0 {
				buffer = append(buffer, '_')
			}
			buffer = append(buffer, character)
			separatorPending = false
			continue
		}

		separatorPending = len(buffer) > 0
	}

	return string(buffer)
}

func sanitizeIdentifier(value string) string {
	buffer := make([]byte, 0, len(value))
	separatorPending := false

	for index := 0; index < len(value); index++ {
		character := value[index]
		isSeparator := character == ' ' || character == '\t' || character == '\n' || character == '\r' || character == '#'
		if isSeparator {
			if !separatorPending {
				buffer = append(buffer, '_')
				separatorPending = true
			}
			continue
		}

		buffer = append(buffer, character)
		separatorPending = false
	}

	return string(buffer)
}

type locationName struct{ sortKey, identifier string }

type catalogBuilder struct {
	servers []processedServer
	names   map[string]locationName
	codes   map[string]string
}

func newCatalogBuilder(capacity int) *catalogBuilder {
	return &catalogBuilder{
		servers: make([]processedServer, 0, capacity),
		names:   make(map[string]locationName),
		codes:   make(map[string]string),
	}
}

func (b *catalogBuilder) location(value string) (string, string) {
	name, ok := b.names[value]
	if !ok {
		name = locationName{normalizeName(value), sanitizeIdentifier(value)}
		b.names[value] = name
	}
	return name.sortKey, name.identifier
}

func Process(rawServers []RawServer) ([]byte, error) {
	builder := newCatalogBuilder(len(rawServers))
	for i := range rawServers {
		if err := builder.add(i, &rawServers[i]); err != nil {
			return nil, err
		}
	}
	return builder.encode()
}

func (b *catalogBuilder) add(index int, server *RawServer) error {
	if len(server.Locations) == 0 {
		return nil
	}

	publicKey := findPublicKey(server.Technologies)
	if publicKey == "" {
		return nil
	}
	if !isWireGuardKey(publicKey) {
		return fmt.Errorf("server %d contains an invalid public key", index)
	}
	if server.Load < 0 || server.Load > 100 {
		return fmt.Errorf("server %d contains an invalid load", index)
	}
	if !isHostname(server.Hostname) {
		return fmt.Errorf("server %d contains an invalid hostname", index)
	}

	location := server.Locations[0]
	countryCode, ok := b.codes[location.Country.Code]
	if !ok {
		countryCode = strings.ToLower(location.Country.Code)
		if !isCountryCode(countryCode) {
			return fmt.Errorf("server %d contains an invalid country code", index)
		}
		b.codes[location.Country.Code] = countryCode
	}

	countrySort, country := b.location(location.Country.Name)
	citySort, city := b.location(location.Country.City.Name)
	if countrySort == "" || citySort == "" {
		return fmt.Errorf("server %d contains an invalid location", index)
	}
	address, err := netip.ParseAddr(server.Station)
	if err != nil || !address.Is4() {
		return fmt.Errorf("server %d contains an invalid IPv4 address", index)
	}
	addressBytes := address.As4()

	number, numberValue, numberIsInteger, hostnameOverride, err := parseServerIdentity(
		server.Hostname,
		countryCode,
	)
	if err != nil {
		return fmt.Errorf("server %d: %w", index, err)
	}

	if numberIsInteger && int64(numberValue) > maxSafeServerNumber {
		return fmt.Errorf("server %d exceeds the safe server number range", index)
	}

	b.servers = append(b.servers, processedServer{
		country:          country,
		city:             city,
		countrySort:      countrySort,
		citySort:         citySort,
		countryCode:      countryCode,
		number:           number,
		numberValue:      numberValue,
		numberIsInteger:  numberIsInteger,
		publicKey:        publicKey,
		load:             server.Load,
		groupMask:        buildGroupMask(server.Groups),
		ipNumber:         binary.BigEndian.Uint32(addressBytes[:]),
		hostnameOverride: hostnameOverride,
	})
	return nil
}

func (b *catalogBuilder) encode() ([]byte, error) {
	processedServers := b.servers
	if len(processedServers) == 0 {
		return nil, errors.New("upstream catalog contains no usable servers")
	}

	sortProcessedServers(processedServers)
	assignDeduplicationSuffixes(processedServers)

	publicKeys, keyIndexes := buildPublicKeyIndex(processedServers)
	countries := buildCountryNodes(processedServers, keyIndexes)
	return buildJSON(publicKeys, countries)
}

func findPublicKey(technologies []Technology) string {
	for _, technology := range technologies {
		for _, metadata := range technology.Metadata {
			if metadata.Name == "public_key" {
				return metadata.Value
			}
		}
	}

	return ""
}

func isWireGuardKey(value string) bool {
	if len(value) != 44 || value[43] != '=' {
		return false
	}

	var decoded [33]byte
	length, err := base64.StdEncoding.Decode(decoded[:], []byte(value))
	return err == nil && length == 32
}

func isCountryCode(value string) bool {
	if len(value) != 2 {
		return false
	}

	for index := 0; index < len(value); index++ {
		if value[index] < 'a' || value[index] > 'z' {
			return false
		}
	}

	return true
}

func isHostname(value string) bool {
	if len(value) == 0 || len(value) > 253 || strings.HasSuffix(value, ".") {
		return false
	}

	for label := range strings.SplitSeq(value, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}

		for index := 0; index < len(label); index++ {
			character := label[index]
			if (character >= 'a' && character <= 'z') ||
				(character >= 'A' && character <= 'Z') ||
				(character >= '0' && character <= '9') ||
				character == '-' {
				continue
			}
			return false
		}
	}

	return true
}

func isSafeIdentifier(value string) bool {
	if value == "" {
		return false
	}

	for index := 0; index < len(value); index++ {
		character := value[index]
		if (character >= 'a' && character <= 'z') ||
			(character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') ||
			character == '.' || character == '_' || character == '-' {
			continue
		}
		return false
	}

	return true
}

func parseServerIdentity(hostname string, countryCode string) (string, int, bool, string, error) {
	hostnamePrefix := countryCode
	if hostnamePrefix == "gb" {
		hostnamePrefix = "uk"
	}

	extractedNumber := extractNumber(hostname)
	numberValue := 0
	if extractedNumber != "" {
		parsedNumber, err := strconv.Atoi(extractedNumber)
		if err != nil {
			return "", 0, false, "", errors.New("hostname contains an invalid server number")
		}
		numberValue = parsedNumber
	}

	if strings.HasSuffix(hostname, ".nordvpn.com") {
		baseHostname := strings.TrimSuffix(hostname, ".nordvpn.com")
		numberHasLeadingZero := len(extractedNumber) > 1 && extractedNumber[0] == '0'
		if extractedNumber != "" && !numberHasLeadingZero && hostnamePrefix+extractedNumber == baseHostname {
			return extractedNumber, numberValue, true, "", nil
		}
		if !isSafeIdentifier(baseHostname) {
			return "", 0, false, "", errors.New("hostname contains an invalid server identifier")
		}
		return baseHostname, numberValue, false, "", nil
	}

	if extractedNumber != "" {
		return strconv.Itoa(numberValue), numberValue, true, hostname, nil
	}

	return "wg", 0, false, hostname, nil
}

func buildGroupMask(groups []Group) int {
	mask := 0
	for _, group := range groups {
		switch group.Identifier {
		case "legacy_standard":
			mask |= 1
		case "legacy_p2p":
			mask |= 2
		case "legacy_dedicated_ip":
			mask |= 4
		case "legacy_onion_over_vpn":
			mask |= 8
		case "legacy_double_vpn":
			mask |= 16
		}
	}
	return mask
}

func sortProcessedServers(servers []processedServer) {
	sort.Slice(servers, func(firstIndex int, secondIndex int) bool {
		first := &servers[firstIndex]
		second := &servers[secondIndex]

		if first.countrySort != second.countrySort {
			return first.countrySort < second.countrySort
		}
		if first.country != second.country {
			return first.country < second.country
		}
		if first.countryCode != second.countryCode {
			return first.countryCode < second.countryCode
		}
		if first.citySort != second.citySort {
			return first.citySort < second.citySort
		}
		if first.city != second.city {
			return first.city < second.city
		}
		if first.numberValue != second.numberValue {
			return first.numberValue < second.numberValue
		}
		if first.number != second.number {
			return first.number < second.number
		}
		if first.numberIsInteger != second.numberIsInteger {
			return first.numberIsInteger
		}
		if first.hostnameOverride != second.hostnameOverride {
			return first.hostnameOverride < second.hostnameOverride
		}
		if first.ipNumber != second.ipNumber {
			return first.ipNumber < second.ipNumber
		}
		if first.publicKey != second.publicKey {
			return first.publicKey < second.publicKey
		}
		if first.groupMask != second.groupMask {
			return first.groupMask < second.groupMask
		}
		return first.load < second.load
	})
}

func assignDeduplicationSuffixes(servers []processedServer) {
	count := 0
	for i := 1; i < len(servers); i++ {
		prev, current := &servers[i-1], &servers[i]
		if current.country != prev.country || current.countryCode != prev.countryCode || current.city != prev.city || current.number != prev.number {
			count = 0
			continue
		}
		count++
		current.deduplicationSuffix = "_" + strconv.Itoa(count)
	}
}

func buildPublicKeyIndex(servers []processedServer) ([]string, map[string]int) {
	indexes := make(map[string]int, len(servers))
	type keyCount struct {
		key   string
		count int
	}
	for i := range servers {
		indexes[servers[i].publicKey]++
	}
	keys := make([]keyCount, 0, len(indexes))
	for key, count := range indexes {
		keys = append(keys, keyCount{key, count})
	}
	slices.SortFunc(keys, func(a, b keyCount) int {
		if diff := cmp.Compare(b.count, a.count); diff != 0 {
			return diff
		}
		return strings.Compare(a.key, b.key)
	})
	ordered := make([]string, len(keys))
	for i, k := range keys {
		indexes[k.key] = i
		ordered[i] = k.key
	}
	return ordered, indexes
}

func buildCountryNodes(servers []processedServer, keyIndexes map[string]int) []countryNode {
	countries := make([]countryNode, 0)

	for i := range servers {
		server := &servers[i]
		if len(countries) == 0 ||
			countries[len(countries)-1].name != server.country ||
			countries[len(countries)-1].countryCode != server.countryCode {
			countries = append(countries, countryNode{
				name:        server.country,
				countryCode: server.countryCode,
			})
		}

		country := &countries[len(countries)-1]
		if len(country.cities) == 0 || country.cities[len(country.cities)-1].name != server.city {
			country.cities = append(country.cities, cityNode{name: server.city})
		}

		city := &country.cities[len(country.cities)-1]
		server.keyIndex = keyIndexes[server.publicKey]
		city.servers = servers[i-len(city.servers) : i+1 : i+1]
	}

	return countries
}

func buildJSON(keys []string, countries []countryNode) ([]byte, error) {
	bufferCapacity := len(keys)*43 + 6
	for _, country := range countries {
		bufferCapacity += len(country.name) + len(country.countryCode) + 8
		for _, city := range country.cities {
			bufferCapacity += len(city.name) + 32 + len(city.servers)*24
		}
	}
	keyCounts := make([]int, len(keys))
	buffer := make([]byte, 0, bufferCapacity)
	buffer = append(buffer, '[', '"')

	for _, key := range keys {
		buffer = append(buffer, strings.TrimSuffix(key, "=")...)
	}
	buffer = append(buffer, '"', ',', '[')

	for countryIndex, country := range countries {
		if countryIndex > 0 {
			buffer = append(buffer, ',')
		}

		buffer = append(buffer, '[')
		var err error
		buffer, err = jsontext.AppendQuote(buffer, country.name)
		if err != nil {
			return nil, fmt.Errorf("encode country name: %w", err)
		}
		buffer = append(buffer, ',')
		buffer = strconv.AppendQuote(buffer, country.countryCode)
		buffer = append(buffer, ',', '[')

		for cityIndex, city := range country.cities {
			if cityIndex > 0 {
				buffer = append(buffer, ',')
			}

			defaultKeyIndex, defaultGroupMask := cityDefaults(city.servers, keyCounts)

			buffer = append(buffer, '[')
			buffer, err = jsontext.AppendQuote(buffer, city.name)
			if err != nil {
				return nil, fmt.Errorf("encode city name: %w", err)
			}
			buffer = append(buffer, ',')
			buffer = strconv.AppendInt(buffer, int64(defaultKeyIndex), 10)
			buffer = append(buffer, ',')
			buffer = strconv.AppendInt(buffer, int64(defaultGroupMask), 10)

			var exceptions []byte
			lastNumber := 0
			var lastIP uint32

			for i := range city.servers {
				server := &city.servers[i]
				isException := !server.numberIsInteger ||
					server.keyIndex != defaultKeyIndex ||
					server.groupMask != defaultGroupMask ||
					server.deduplicationSuffix != "" ||
					server.hostnameOverride != ""
				ipDelta := int64(server.ipNumber) - int64(lastIP)

				if isException {
					packedValue := (-1 << 7) | (server.load & 0x7f)
					buffer = appendPackedServer(buffer, packedValue, ipDelta)
					lastIP = server.ipNumber

					if server.numberIsInteger {
						lastNumber = server.numberValue
					}
					exceptions = appendException(exceptions, server, defaultKeyIndex, defaultGroupMask)
					continue
				}

				numberDelta := server.numberValue - lastNumber
				if numberDelta < 0 || numberDelta > maxPackedNumberDelta {
					return nil, errors.New("server number delta exceeds the packed format")
				}

				packedValue := (numberDelta << 7) | (server.load & 0x7f)
				buffer = appendPackedServer(buffer, packedValue, ipDelta)
				lastNumber = server.numberValue
				lastIP = server.ipNumber
			}

			if len(exceptions) > 0 {
				buffer = append(buffer, exceptions...)
				buffer = append(buffer, ']')
			}

			buffer = append(buffer, ']')
		}

		buffer = append(buffer, ']', ']')
	}

	buffer = append(buffer, ']', ']')
	return buffer, nil
}

func cityDefaults(servers []processedServer, keyCounts []int) (int, int) {
	var groups [32]int
	key, mask := 0, 0
	for i := range servers {
		k, g := servers[i].keyIndex, servers[i].groupMask
		keyCounts[k]++
		groups[g]++
		if keyCounts[k] > keyCounts[key] || (keyCounts[k] == keyCounts[key] && k < key) {
			key = k
		}
		if groups[g] > groups[mask] || (groups[g] == groups[mask] && g < mask) {
			mask = g
		}
	}
	for i := range servers {
		keyCounts[servers[i].keyIndex] = 0
	}
	return key, mask
}

func appendPackedServer(buffer []byte, packedValue int, ipDelta int64) []byte {
	buffer = append(buffer, ',')
	buffer = strconv.AppendInt(buffer, int64(packedValue), 10)
	buffer = append(buffer, ',')
	return strconv.AppendInt(buffer, ipDelta, 10)
}

func appendException(dst []byte, server *processedServer, defaultKey, defaultGroup int) []byte {
	if len(dst) == 0 {
		dst = append(dst, ',', '[')
	} else {
		dst = append(dst, ',')
	}
	dst = append(dst, '[')
	if server.numberIsInteger {
		dst = strconv.AppendInt(dst, int64(server.numberValue), 10)
	} else {
		dst = strconv.AppendQuote(dst, server.number)
	}
	key, group := server.keyIndex, server.groupMask
	if key == defaultKey {
		key = -1
	}
	if group == defaultGroup {
		group = -1
	}
	hasHost := server.hostnameOverride != "" || server.deduplicationSuffix != ""
	if key != -1 || group != -1 || hasHost {
		dst = strconv.AppendInt(append(dst, ','), int64(key), 10)
	}
	if group != -1 || hasHost {
		dst = strconv.AppendInt(append(dst, ','), int64(group), 10)
	}
	if hasHost {
		dst = strconv.AppendQuote(append(dst, ','), server.hostnameOverride)
	}
	if server.deduplicationSuffix != "" {
		dst = strconv.AppendQuote(append(dst, ','), server.deduplicationSuffix)
	}
	return append(dst, ']')
}

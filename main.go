package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type Config struct {
	Endpoint    string
	Vars        string
	Format      string
	Bench       int
	History     bool
	Batch       string
	Concurrency int
}

type GraphQLRequest struct {
	Query     string          `json:"query"`
	Variables json.RawMessage `json:"variables,omitempty"`
}

type GraphQLResponse struct {
	Data   json.RawMessage `json:"data"`
	Errors []interface{}   `json:"errors,omitempty"`
}

type HistoryEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Query     string    `json:"query"`
	Endpoint  string    `json:"endpoint"`
}

func main() {
	config := parseFlags()

	if config.History {
		showHistory()
		return
	}

	if config.Endpoint == "" {
		fmt.Println("Error: --endpoint is required")
		flag.Usage()
		os.Exit(1)
	}

	if config.Batch != "" {
		executeBatch(config)
		return
	}

	runInteractive(config)
}

func parseFlags() *Config {
	config := &Config{}

	flag.StringVar(&config.Endpoint, "endpoint", "", "GraphQL endpoint URL")
	flag.StringVar(&config.Vars, "vars", "", "GraphQL variables as JSON string")
	flag.StringVar(&config.Format, "format", "pretty", "Output format: pretty/json/table")
	flag.IntVar(&config.Bench, "bench", 0, "Performance test: repeat query N times")
	flag.BoolVar(&config.History, "history", false, "Show query history")
	flag.StringVar(&config.Batch, "batch", "", "Batch queries from YAML file")
	flag.IntVar(&config.Concurrency, "concurrency", 5, "Concurrency limit for batch queries")

	flag.Parse()
	return config
}

func runInteractive(config *Config) {
	reader := bufio.NewReader(os.Stdin)

	for {
		fmt.Print("\nGraphQL> ")
		query, err := reader.ReadString('\n')
		if err != nil {
			fmt.Printf("Error reading input: %v\n", err)
			continue
		}

		query = strings.TrimSpace(query)
		if query == "" {
			continue
		}

		if query == "exit" || query == "quit" {
			fmt.Println("Goodbye!")
			break
		}

		if query == "schema" || query == "introspect" {
			introspectSchema(config)
			continue
		}

		executeQuery(config, query)
	}
}

func executeQuery(config *Config, query string) {
	saveToHistory(query, config.Endpoint)

	var variables json.RawMessage
	if config.Vars != "" {
		variables = json.RawMessage(config.Vars)
	}

	if config.Bench > 0 {
		runBenchmark(config, query, variables)
		return
	}

	start := time.Now()
	resp, err := sendGraphQLRequest(config.Endpoint, query, variables)
	duration := time.Since(start)

	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}

	fmt.Printf("\nRequest completed in %.2fms\n", float64(duration.Microseconds())/1000)
	outputResponse(resp.Data, config.Format)
}

func sendGraphQLRequest(endpoint, query string, variables json.RawMessage) (*GraphQLResponse, error) {
	reqBody := GraphQLRequest{
		Query:     query,
		Variables: variables,
	}

	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	req, err := http.NewRequest("POST", endpoint, bytes.NewBuffer(jsonBody))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	var gqlResp GraphQLResponse
	if err := json.Unmarshal(body, &gqlResp); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w\nRaw response: %s", err, string(body))
	}

	if len(gqlResp.Errors) > 0 {
		fmt.Println("GraphQL Errors:")
		for _, e := range gqlResp.Errors {
			fmt.Printf("  - %v\n", e)
		}
	}

	return &gqlResp, nil
}

func outputResponse(data json.RawMessage, format string) {
	switch format {
	case "json":
		fmt.Println(string(data))
	case "table":
		outputAsTable(data)
	case "pretty":
		fallthrough
	default:
		var prettyJSON bytes.Buffer
		if err := json.Indent(&prettyJSON, data, "", "  "); err != nil {
			fmt.Println(string(data))
			return
		}
		fmt.Println(prettyJSON.String())
	}
}

func outputAsTable(data json.RawMessage) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		fmt.Println(string(data))
		return
	}

	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	fmt.Println("\n+-------------------+-------------------------------------------------------+")
	fmt.Println("| Field             | Value                                                 |")
	fmt.Println("+-------------------+-------------------------------------------------------+")

	for _, k := range keys {
		var val interface{}
		if err := json.Unmarshal(obj[k], &val); err != nil {
			val = string(obj[k])
		}

		jsonBytes, err := json.Marshal(val)
		var valStr string
		if err != nil {
			valStr = string(obj[k])
		} else {
			valStr = string(jsonBytes)
		}

		if len(valStr) > 50 {
			valStr = valStr[:47] + "..."
		}
		valStr = strings.ReplaceAll(valStr, "\n", " ")
		fmt.Printf("| %-17s | %-53s |\n", k, valStr)
	}

	fmt.Println("+-------------------+-------------------------------------------------------+")
}

func introspectSchema(config *Config) {
	introspectionQuery := `
		query IntrospectionQuery {
			__schema {
				queryType { name }
				mutationType { name }
				types {
					kind
					name
					description
					fields(includeDeprecated: true) {
						name
						description
						args {
							name
							description
							type { ...TypeRef }
							defaultValue
						}
						type { ...TypeRef }
						isDeprecated
						deprecationReason
					}
					inputFields {
						name
						description
						type { ...TypeRef }
						defaultValue
					}
					interfaces { ...TypeRef }
					enumValues(includeDeprecated: true) {
						name
						description
						isDeprecated
						deprecationReason
					}
					possibleTypes { ...TypeRef }
				}
			}
		}
		fragment TypeRef on __Type {
			kind
			name
			ofType {
				kind
				name
				ofType {
					kind
					name
					ofType {
						kind
						name
						ofType {
							kind
							name
							ofType {
								kind
								name
								ofType {
									kind
									name
									ofType { kind name }
								}
							}
						}
					}
				}
			}
		}
	`

	fmt.Println("\nFetching schema...")
	resp, err := sendGraphQLRequest(config.Endpoint, introspectionQuery, nil)
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}

	var result map[string]interface{}
	if err := json.Unmarshal(resp.Data, &result); err != nil {
		fmt.Printf("Error parsing schema: %v\n", err)
		return
	}

	schema, ok := result["__schema"].(map[string]interface{})
	if !ok {
		fmt.Println("Invalid schema response")
		return
	}

	printSchema(schema)
}

func printSchema(schema map[string]interface{}) {
	if queryType, ok := schema["queryType"].(map[string]interface{}); ok {
		fmt.Printf("\n=== Query Type: %s ===\n", queryType["name"])
	}

	if mutationType, ok := schema["mutationType"].(map[string]interface{}); ok && mutationType != nil {
		fmt.Printf("\n=== Mutation Type: %s ===\n", mutationType["name"])
	}

	types, ok := schema["types"].([]interface{})
	if !ok {
		return
	}

	fmt.Println("\n=== Types ===")
	for _, t := range types {
		typeMap, ok := t.(map[string]interface{})
		if !ok {
			continue
		}

		name := fmt.Sprintf("%v", typeMap["name"])
		kind := fmt.Sprintf("%v", typeMap["kind"])

		if strings.HasPrefix(name, "__") {
			continue
		}

		fmt.Printf("\n%s (%s)\n", name, kind)

		if fields, ok := typeMap["fields"].([]interface{}); ok && fields != nil {
			fmt.Println("  Fields:")
			for _, f := range fields {
				field := f.(map[string]interface{})
				fieldName := fmt.Sprintf("%v", field["name"])
				fieldType := formatType(field["type"])
				fmt.Printf("    - %s: %s\n", fieldName, fieldType)
			}
		}

		if kind == "INTERFACE" {
			if possibleTypes, ok := typeMap["possibleTypes"].([]interface{}); ok && possibleTypes != nil {
				fmt.Println("  Possible Types:")
				for _, pt := range possibleTypes {
					ptMap := pt.(map[string]interface{})
					ptName := fmt.Sprintf("%v", ptMap["name"])
					fmt.Printf("    - %s\n", ptName)
				}
			}
		}

		if kind == "UNION" {
			if possibleTypes, ok := typeMap["possibleTypes"].([]interface{}); ok && possibleTypes != nil {
				fmt.Println("  Possible Types:")
				for _, pt := range possibleTypes {
					ptMap := pt.(map[string]interface{})
					ptName := fmt.Sprintf("%v", ptMap["name"])
					fmt.Printf("    - %s\n", ptName)
				}
			}
		}
	}
}

func formatType(t interface{}) string {
	if t == nil {
		return "null"
	}

	typeMap, ok := t.(map[string]interface{})
	if !ok {
		return fmt.Sprintf("%v", t)
	}

	kind := fmt.Sprintf("%v", typeMap["kind"])
	name := typeMap["name"]

	switch kind {
	case "NON_NULL":
		return formatType(typeMap["ofType"]) + "!"
	case "LIST":
		return "[" + formatType(typeMap["ofType"]) + "]"
	default:
		if name != nil {
			return fmt.Sprintf("%v", name)
		}
		return kind
	}
}

func saveToHistory(query, endpoint string) {
	history := loadHistory()

	entry := HistoryEntry{
		Timestamp: time.Now(),
		Query:     query,
		Endpoint:  endpoint,
	}

	history = append([]HistoryEntry{entry}, history...)

	if len(history) > 20 {
		history = history[:20]
	}

	saveHistory(history)
}

func loadHistory() []HistoryEntry {
	home, _ := os.UserHomeDir()
	historyFile := home + "/.graphql_tool_history"

	data, err := os.ReadFile(historyFile)
	if err != nil {
		return []HistoryEntry{}
	}

	var history []HistoryEntry
	if err := json.Unmarshal(data, &history); err != nil {
		return []HistoryEntry{}
	}

	return history
}

func saveHistory(history []HistoryEntry) {
	home, _ := os.UserHomeDir()
	historyFile := home + "/.graphql_tool_history"

	data, _ := json.MarshalIndent(history, "", "  ")
	os.WriteFile(historyFile, data, 0644)
}

func showHistory() {
	history := loadHistory()

	if len(history) == 0 {
		fmt.Println("No query history found.")
		return
	}

	fmt.Println("\n=== Query History ===")
	for i, entry := range history {
		fmt.Printf("\n[%d] %s\n  Endpoint: %s\n  Query: %s\n",
			i+1, entry.Timestamp.Format(time.RFC3339), entry.Endpoint, entry.Query)
	}
}

func runBenchmark(config *Config, query string, variables json.RawMessage) {
	fmt.Printf("Running benchmark: %d iterations...\n", config.Bench)

	durations := make([]time.Duration, config.Bench)

	for i := 0; i < config.Bench; i++ {
		start := time.Now()
		_, err := sendGraphQLRequest(config.Endpoint, query, variables)
		durations[i] = time.Since(start)

		if err != nil {
			fmt.Printf("Error on iteration %d: %v\n", i+1, err)
			return
		}

		if (i+1)%10 == 0 {
			fmt.Printf("Completed %d/%d...\n", i+1, config.Bench)
		}
	}

	sort.Slice(durations, func(i, j int) bool {
		return durations[i] < durations[j]
	})

	p50 := durations[config.Bench*50/100]
	p95 := durations[config.Bench*95/100]
	p99 := durations[config.Bench*99/100]

	fmt.Println("\n=== Benchmark Results ===")
	fmt.Printf("Total Requests: %d\n", config.Bench)
	fmt.Printf("P50 Latency:  %.2fms\n", float64(p50.Microseconds())/1000)
	fmt.Printf("P95 Latency:  %.2fms\n", float64(p95.Microseconds())/1000)
	fmt.Printf("P99 Latency:  %.2fms\n", float64(p99.Microseconds())/1000)
	fmt.Printf("Min Latency:  %.2fms\n", float64(durations[0].Microseconds())/1000)
	fmt.Printf("Max Latency:  %.2fms\n", float64(durations[len(durations)-1].Microseconds())/1000)
}

func executeBatch(config *Config) {
	queries, err := parseSimpleYAML(config.Batch)
	if err != nil {
		fmt.Printf("Error parsing YAML: %v\n", err)
		return
	}

	fmt.Printf("Executing %d queries from %s (concurrency: %d)\n", len(queries), config.Batch, config.Concurrency)

	semaphore := make(chan struct{}, config.Concurrency)
	var wg sync.WaitGroup
	results := make(chan string, len(queries))

	for i, q := range queries {
		wg.Add(1)
		go func(idx int, query string) {
			defer wg.Done()

			semaphore <- struct{}{}
			defer func() { <-semaphore }()

			start := time.Now()
			resp, err := sendGraphQLRequest(config.Endpoint, query, nil)
			duration := time.Since(start)

			if err != nil {
				results <- fmt.Sprintf("[%d] ERROR: %v", idx+1, err)
				return
			}

			if len(resp.Errors) > 0 {
				results <- fmt.Sprintf("[%d] FAILED (%.2fms): %v", idx+1, float64(duration.Microseconds())/1000, resp.Errors)
				return
			}

			results <- fmt.Sprintf("[%d] SUCCESS (%.2fms)", idx+1, float64(duration.Microseconds())/1000)
		}(i, q)
	}

	wg.Wait()
	close(results)

	fmt.Println("\n=== Batch Results ===")
	successCount := 0
	failCount := 0

	for r := range results {
		fmt.Println(r)
		if strings.Contains(r, "SUCCESS") {
			successCount++
		} else {
			failCount++
		}
	}

	fmt.Printf("\nSummary: %d successful, %d failed\n", successCount, failCount)
}

func parseSimpleYAML(filename string) ([]string, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}

	var queries []string
	lines := strings.Split(string(data), "\n")

	inQuery := false
	var currentQuery strings.Builder

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		if strings.HasPrefix(trimmed, "- ") {
			if inQuery {
				queries = append(queries, strings.TrimSpace(currentQuery.String()))
				currentQuery.Reset()
			}
			inQuery = true
			queryLine := strings.TrimPrefix(trimmed, "- ")
			queryLine = strings.Trim(queryLine, "\"'")
			currentQuery.WriteString(queryLine)
			currentQuery.WriteString(" ")
		} else if inQuery && (strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "\t")) {
			currentQuery.WriteString(strings.TrimSpace(line))
			currentQuery.WriteString(" ")
		}
	}

	if inQuery {
		queries = append(queries, strings.TrimSpace(currentQuery.String()))
	}

	return queries, nil
}

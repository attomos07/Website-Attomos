package railwayapi
// Package railwayapi consulta la API pública de Railway (GraphQL) para saber
// cuánto consume el proyecto de cada cliente del white label.
//
// Necesita la variable RAILWAY_API_TOKEN con un token de cuenta o de
// workspace (Railway → Account Settings → Tokens). Los tokens de proyecto no
// sirven para consultar el uso.
//
// Las tarifas son las mismas que usa la CLI oficial de Railway
// (github.com/railwayapp/cli, src/commands/usage.rs) para calcular el costo:
// los valores de uso vienen acumulados por minuto.
package railwayapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var endpoint = "https://backboard.railway.com/graphql/v2" // var: las pruebas lo apuntan a un servidor falso

// Tarifas de Railway (USD). Si Railway cambia sus precios, se actualizan aquí.
const (
	minutesInMonth      = 43200.0
	PriceMemoryGBMinute = 10.0 / minutesInMonth // $10 por GB de RAM al mes
	PriceVCPUMinute     = 20.0 / minutesInMonth // $20 por vCPU al mes
	PriceEgressGB       = 0.05                  // $0.05 por GB de salida
	PriceDiskGBMinute   = 0.15 / minutesInMonth // $0.15 por GB de volumen al mes
	PriceBackupGBMinute = PriceDiskGBMinute     // backups, igual que volumen
)

// ErrNoToken — falta RAILWAY_API_TOKEN.
var ErrNoToken = errors.New("falta configurar RAILWAY_API_TOKEN")

var httpClient = &http.Client{Timeout: 20 * time.Second}

// Configured — true si hay token para consultar la API.
func Configured() bool { return strings.TrimSpace(os.Getenv("RAILWAY_API_TOKEN")) != "" }

// ── ID del proyecto ─────────────────────────────────────────────────────────

var uuidRe = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

// ParseProjectID acepta el ID o la liga del proyecto como sale en el navegador
// (railway.com/project/<id>/...) y regresa solo el ID.
func ParseProjectID(input string) string {
	input = strings.TrimSpace(input)
	if i := strings.Index(input, "/project/"); i >= 0 {
		if m := uuidRe.FindString(input[i:]); m != "" {
			return strings.ToLower(m)
		}
	}
	if m := uuidRe.FindString(input); m != "" {
		return strings.ToLower(m)
	}
	return ""
}

// ── Petición GraphQL ────────────────────────────────────────────────────────

func query(ctx context.Context, q string, vars map[string]any, out any) error {
	token := strings.TrimSpace(os.Getenv("RAILWAY_API_TOKEN"))
	if token == "" {
		return ErrNoToken
	}
	body, _ := json.Marshal(map[string]any{"query": q, "variables": vars})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	res, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("railway: %w", err)
	}
	defer res.Body.Close()

	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.NewDecoder(res.Body).Decode(&envelope); err != nil {
		return fmt.Errorf("railway: respuesta inválida (HTTP %d)", res.StatusCode)
	}
	if len(envelope.Errors) > 0 {
		return fmt.Errorf("railway: %s", envelope.Errors[0].Message)
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("railway: HTTP %d", res.StatusCode)
	}
	return json.Unmarshal(envelope.Data, out)
}

// ── Información del proyecto ────────────────────────────────────────────────

// ProjectInfo — lo que se guarda al vincular el proyecto de un cliente.
type ProjectInfo struct {
	ID            string
	Name          string
	EnvironmentID string // ambiente "production" (o el primero)
	Domain        string // dominio *.up.railway.app del servicio web
	CustomDomain  string // dominio propio, si ya tiene uno conectado
	BucketID      string
}

const projectInfoQuery = `
query ProjectInfo($id: String!) {
  project(id: $id) {
    id
    name
    environments {
      edges {
        node {
          id
          name
          serviceInstances {
            edges {
              node {
                serviceName
                domains {
                  serviceDomains { domain }
                  customDomains { domain }
                }
              }
            }
          }
        }
      }
    }
    buckets { edges { node { id name } } }
  }
}`

// GetProjectInfo trae nombre, dominio y bucket del proyecto.
func GetProjectInfo(ctx context.Context, projectID string) (*ProjectInfo, error) {
	var out struct {
		Project *struct {
			ID           string `json:"id"`
			Name         string `json:"name"`
			Environments struct {
				Edges []struct {
					Node struct {
						ID               string `json:"id"`
						Name             string `json:"name"`
						ServiceInstances struct {
							Edges []struct {
								Node struct {
									ServiceName string `json:"serviceName"`
									Domains     struct {
										ServiceDomains []struct {
											Domain string `json:"domain"`
										} `json:"serviceDomains"`
										CustomDomains []struct {
											Domain string `json:"domain"`
										} `json:"customDomains"`
									} `json:"domains"`
								} `json:"node"`
							} `json:"edges"`
						} `json:"serviceInstances"`
					} `json:"node"`
				} `json:"edges"`
			} `json:"environments"`
			Buckets struct {
				Edges []struct {
					Node struct {
						ID string `json:"id"`
					} `json:"node"`
				} `json:"edges"`
			} `json:"buckets"`
		} `json:"project"`
	}
	if err := query(ctx, projectInfoQuery, map[string]any{"id": projectID}, &out); err != nil {
		return nil, err
	}
	if out.Project == nil {
		return nil, errors.New("railway: proyecto no encontrado")
	}
	p := out.Project
	info := &ProjectInfo{ID: p.ID, Name: p.Name}

	// Ambiente de producción, o el primero si no se llama así.
	envIdx := -1
	for i, e := range p.Environments.Edges {
		if strings.EqualFold(e.Node.Name, "production") {
			envIdx = i
			break
		}
	}
	if envIdx < 0 && len(p.Environments.Edges) > 0 {
		envIdx = 0
	}
	if envIdx >= 0 {
		env := p.Environments.Edges[envIdx].Node
		info.EnvironmentID = env.ID
		// El servicio con dominio público es la app (la base de datos no tiene).
		for _, si := range env.ServiceInstances.Edges {
			d := si.Node.Domains
			if info.CustomDomain == "" && len(d.CustomDomains) > 0 {
				info.CustomDomain = d.CustomDomains[0].Domain
			}
			if info.Domain == "" && len(d.ServiceDomains) > 0 {
				info.Domain = d.ServiceDomains[0].Domain
			}
		}
	}
	if len(p.Buckets.Edges) > 0 {
		info.BucketID = p.Buckets.Edges[0].Node.ID
	}
	return info, nil
}

// ── Uso y costo ─────────────────────────────────────────────────────────────

// Usage — consumo de un proyecto en un periodo y lo que cuesta en USD.
type Usage struct {
	MemoryGBMinutes float64 `json:"memoryGbMinutes"`
	VCPUMinutes     float64 `json:"vcpuMinutes"`
	EgressGB        float64 `json:"egressGb"`
	DiskGBMinutes   float64 `json:"diskGbMinutes"`
	BackupGBMinutes float64 `json:"backupGbMinutes"`
	CostUSD         float64 `json:"costUsd"`
}

const usageQuery = `
query ProjectUsage($projectId: String!, $measurements: [MetricMeasurement!]!, $startDate: DateTime!, $endDate: DateTime!) {
  usage(projectId: $projectId, measurements: $measurements, startDate: $startDate, endDate: $endDate, includeDeleted: true) {
    measurement
    value
  }
}`

// GetProjectUsage trae el consumo del proyecto entre start y end, y calcula
// cuánto te cobra Railway por él (sin el bucket, que se cobra aparte).
func GetProjectUsage(ctx context.Context, projectID string, start, end time.Time) (*Usage, error) {
	var out struct {
		Usage []struct {
			Measurement string  `json:"measurement"`
			Value       float64 `json:"value"`
		} `json:"usage"`
	}
	vars := map[string]any{
		"projectId":    projectID,
		"measurements": []string{"MEMORY_USAGE_GB", "CPU_USAGE", "NETWORK_TX_GB", "DISK_USAGE_GB", "BACKUP_USAGE_GB"},
		"startDate":    start.UTC().Format(time.RFC3339),
		"endDate":      end.UTC().Format(time.RFC3339),
	}
	if err := query(ctx, usageQuery, vars, &out); err != nil {
		return nil, err
	}
	u := &Usage{}
	for _, row := range out.Usage {
		switch row.Measurement {
		case "MEMORY_USAGE_GB":
			u.MemoryGBMinutes += row.Value
		case "CPU_USAGE":
			u.VCPUMinutes += row.Value
		case "NETWORK_TX_GB":
			u.EgressGB += row.Value
		case "DISK_USAGE_GB":
			u.DiskGBMinutes += row.Value
		case "BACKUP_USAGE_GB":
			u.BackupGBMinutes += row.Value
		}
	}
	u.CostUSD = u.MemoryGBMinutes*PriceMemoryGBMinute +
		u.VCPUMinutes*PriceVCPUMinute +
		u.EgressGB*PriceEgressGB +
		u.DiskGBMinutes*PriceDiskGBMinute +
		u.BackupGBMinutes*PriceBackupGBMinute
	return u, nil
}

// ── Bucket ──────────────────────────────────────────────────────────────────

const bucketQuery = `
query BucketSize($bucketId: String!, $environmentId: String!) {
  bucketInstanceDetails(bucketId: $bucketId, environmentId: $environmentId) {
    sizeBytes
  }
}`

// GetBucketGB regresa cuántos GB tiene guardados el bucket del proyecto.
func GetBucketGB(ctx context.Context, bucketID, environmentID string) (float64, error) {
	if bucketID == "" || environmentID == "" {
		return 0, nil
	}
	var out struct {
		Details *struct {
			SizeBytes json.RawMessage `json:"sizeBytes"`
		} `json:"bucketInstanceDetails"`
	}
	if err := query(ctx, bucketQuery, map[string]any{"bucketId": bucketID, "environmentId": environmentID}, &out); err != nil {
		return 0, err
	}
	if out.Details == nil {
		return 0, nil
	}
	// BigInt puede venir como número o como texto.
	raw := strings.Trim(string(out.Details.SizeBytes), `"`)
	if raw == "" || raw == "null" {
		return 0, nil
	}
	bytesN, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("railway: tamaño del bucket inválido: %q", raw)
	}
	return bytesN / 1e9, nil
}
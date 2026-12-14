package chain

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// NetworksRepo is genlayerlabs/genlayer-networks, where GenLayer publishes
// every deployment's contract addresses. Its index.json lists the deployments
// newest first; the official consensus monitor reads the same file.
var NetworksRepo = "https://raw.githubusercontent.com/genlayerlabs/genlayer-networks/main/"

// Deployment is one entry of index.json.
type Deployment struct {
	Name    string `json:"name"`
	Book    string `json:"book"`
	Network string `json:"network"`
	Set     string `json:"set"`
}

var httpClient = &http.Client{Timeout: 20 * time.Second}

func getJSON(ctx context.Context, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", url, res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(out)
}

// Deployments returns the published deployments, newest first.
func Deployments(ctx context.Context) ([]Deployment, error) {
	var idx struct {
		Deployments []Deployment `json:"deployments"`
	}
	if err := getJSON(ctx, NetworksRepo+"index.json", &idx); err != nil {
		return nil, err
	}
	return idx.Deployments, nil
}

// Contracts reads a deployment's addresses from its book. base keeps its RPC
// settings; the name and the three contracts come from the deployment.
func Contracts(ctx context.Context, d Deployment, base Network) (Network, error) {
	var book map[string]map[string]map[string]string
	if err := getJSON(ctx, NetworksRepo+d.Book, &book); err != nil {
		return base, err
	}
	set := book[d.Network][d.Set]
	base.Name = d.Name
	base.Staking, base.ConsensusMain, base.Idleness = set["Staking"], set["ConsensusMain"], set["Idleness"]
	if base.Staking == "" || base.ConsensusMain == "" || base.Idleness == "" {
		return base, fmt.Errorf("deployment %s: book has no Staking, ConsensusMain or Idleness address", d.Name)
	}
	return base, nil
}

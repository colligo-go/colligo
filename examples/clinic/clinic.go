package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"regexp"

	"github.com/colligo-go/colligo/cmd/colligo/study"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/transport"
)

const (
	id        = "clinic"
	mostBytes = 16 << 20
)

var (
	cohortPattern = regexp.MustCompile(`^C[0-9]{4}$`)
	md5Pattern    = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

type clinic struct {
	host string
	net  transport.Transport
}

// Clinic makes the adapter of the service at host.
func Clinic(host string) study.Adapter {
	return func(net transport.Transport) source.Source { return clinic{host, net} }
}

func (clinic) ID() string { return id }

func (c clinic) Hosts() []string { return []string{c.host} }

// Key says where the key goes, and [sources.clinic] of the configuration where
// it is: the adapter never sees it.
func (c clinic) Key() source.Key {
	return source.Key{Host: c.host, Header: "X-Clinic-Key", Rate: 5}
}

type cohort struct {
	Samples []struct {
		ID    string `json:"id"`
		Files []struct {
			Address string `json:"url"`
			MD5     string `json:"md5"`
			Size    int64  `json:"size"`
		} `json:"files"`
	} `json:"samples"`
}

func failure(kind model.SourceErrorKind, detail string, cause error) error {
	return &model.SourceError{Source: id, Kind: kind, Detail: detail, Err: cause}
}

func (c clinic) Fetch(ctx context.Context, accession string) (source.Fetched, error) {
	fetched := source.Fetched{Experiment: model.Experiment{ID: accession, Source: id}}
	if !cohortPattern.MatchString(accession) {
		return fetched, failure(model.SourceInvalidAccession, "a cohort is C and four digits, such as C0001", nil)
	}
	if c.net == nil {
		return fetched, failure(model.SourceNoTransport, "the adapter was built without a transport", nil)
	}
	endpoint, err := secret.NewEndpoint("https://" + c.host + "/cohorts/" + accession)
	if err != nil {
		return fetched, failure(model.SourceUnavailable, "CLINIC_HOST is no host", nil)
	}
	resp, err := c.net.Get(ctx, endpoint, nil)
	var absent *transport.NotFoundError
	if errors.As(err, &absent) {
		return fetched, &model.NotFoundError{Source: id, Accession: accession}
	}
	if err != nil {
		return fetched, failure(model.SourceUnavailable, "the transport failed", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, mostBytes+1))
	if err != nil {
		return fetched, failure(model.SourceUnavailable, "the body could not be read", err)
	}
	fetched.Raw = []model.RawResponse{{Source: id, URL: endpoint, StatusCode: resp.Status, ContentType: resp.ContentType, Body: body}}
	if len(body) > mostBytes {
		return fetched, failure(model.SourceTooLarge, "the body is larger than a cohort can be", nil)
	}
	var answer cohort
	if resp.Status != http.StatusOK || json.Unmarshal(body, &answer) != nil {
		return fetched, failure(model.SourceUnexpectedStatus, "the answer is no cohort", nil)
	}
	if len(answer.Samples) == 0 {
		return fetched, &model.NotFoundError{Source: id, Accession: accession}
	}
	for i := range answer.Samples {
		sample, err := answer.sample(i, accession)
		if err != nil {
			return fetched, err
		}
		fetched.Samples = append(fetched.Samples, sample)
	}
	return fetched, nil
}

func (c cohort) sample(i int, accession string) (model.Sample, error) {
	listed := c.Samples[i]
	sample := model.Sample{ID: listed.ID, ExperimentID: accession, Accession: listed.ID}
	if listed.ID == "" {
		return sample, failure(model.SourceNoUsableRuns, "a sample has no id", nil)
	}
	for _, f := range listed.Files {
		endpoint, err := secret.NewEndpoint(f.Address)
		if err != nil || endpoint.Host() == "" || !md5Pattern.MatchString(f.MD5) || f.Size < 0 {
			return sample, failure(model.SourceNoUsableRuns, "a file has no address, MD5 or size that can be used", nil)
		}
		sample.Artifacts = append(sample.Artifacts, model.Artifact{
			URL: endpoint, Name: secret.NewName(path.Base(f.Address)), Size: f.Size, MD5: f.MD5, Format: "fastq"})
	}
	return sample, nil
}

func (c clinic) Resolve(ctx context.Context, sample model.Sample) ([]model.Artifact, error) {
	fetched, err := c.Fetch(ctx, sample.ExperimentID)
	if err != nil {
		return nil, err
	}
	for _, s := range fetched.Samples {
		if s.Accession == sample.Accession {
			return s.Artifacts, nil
		}
	}
	return nil, &model.NotFoundError{Source: id, Accession: sample.Accession}
}

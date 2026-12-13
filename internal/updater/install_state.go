package updater

import (
	"errors"
	"os"
	"time"
)

// InstallStatus deliberately excludes paths, signed manifests and local secrets.
type InstallStatus struct {
	Product         string `json:"product"`
	Status          string `json:"status"`
	PreviousVersion string `json:"previousVersion"`
	Version         string `json:"version"`
	Time            string `json:"time"`
}

type installation struct {
	Last     InstallStatus `json:"last"`
	Current  *Pending      `json:"current,omitempty"`
	Previous *Pending      `json:"previous,omitempty"`
}

func getInstallation(product string) (installation, error) {
	var state installation
	err := readRecord(product, stateName, &state)
	if os.IsNotExist(err) {
		return installation{}, nil
	}
	if err != nil {
		return installation{}, err
	}
	if state.Last.Product != product || state.Current != nil && state.Current.Product != product || state.Previous != nil && state.Previous.Product != product {
		return installation{}, errInvalidUpdate
	}
	return state, nil
}
func LastInstall(product string) (*InstallStatus, error) {
	state, err := getInstallation(product)
	if err != nil || state.Last.Status == "" {
		return nil, err
	}
	return &state.Last, nil
}

func InstalledPackage(product string) (*Pending, error) {
	state, err := getInstallation(product)
	if err != nil || state.Current == nil {
		return nil, err
	}
	if err = verifySavedPackage(*state.Current); err != nil {
		return nil, err
	}
	return state.Current, nil
}

func verifySavedPackage(p Pending) error {
	if err := validateRecord(p); err != nil {
		return err
	}
	return VerifyHistorical(p)
}

func (s *installation) record(p Pending, status string) error {
	s.Last = InstallStatus{Product: p.Product, PreviousVersion: Version, Version: p.Version, Status: status, Time: time.Now().UTC().Format(time.RFC3339Nano)}
	if status == "installed" {
		s.Previous = s.Current
		s.Current = &p
	}
	auditLog(status, "product", p.Product, "from", Version, "version", p.Version)
	return writeRecord(p.Product, stateName, s)
}

func rollbackPackage(product string) (*Pending, error) {
	state, err := getInstallation(product)
	if err != nil {
		return nil, err
	}
	if state.Current == nil || state.Current.Version != Version || state.Previous == nil {
		return nil, errors.New("没有本机可用的已签名旧版本")
	}
	return state.Previous, nil
}

func RollbackAvailable(product string) bool {
	p, err := rollbackPackage(product)
	return err == nil && verifyChoice(*p, true) == nil
}

// Historical packages are allowed only for an explicit lower-version rollback.
func verifyChoice(p Pending, rollback bool) error {
	if err := validateRecord(p); err != nil {
		return err
	}
	cmp, err := CompareRelease(p.Version, Version)
	if err != nil || rollback && cmp >= 0 || cmp == 0 {
		return errInvalidUpdate
	}
	if rollback {
		if !rollbackAllowed(p.Product, p.Version, p.Channel) {
			return ErrPolicyChanged
		}
		return VerifyHistorical(p)
	}
	return VerifyPending(p)
}

package usagehistory

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

const priceFile = "usage-prices.json"

func ValidPrice(rate api.UsagePrice) bool {
	if rate.Input == nil || rate.Output == nil {
		return false
	}
	// A price must remain representable for a report with an int64 token total.
	const maxRate = math.MaxFloat64 / (float64(math.MaxInt64) / 1e6)
	for _, n := range []*float64{rate.Input, rate.Output, rate.CacheRead, rate.CacheWrite} {
		if n != nil && (*n < 0 || *n >= maxRate || math.IsNaN(*n)) {
			return false
		}
	}
	return true
}

func ReadPrices(stateDir string) (map[string]api.UsagePrice, error) {
	prices := make(map[string]api.UsagePrice)
	data, err := privatefile.ReadAll(filepath.Join(stateDir, priceFile))
	if errors.Is(err, os.ErrNotExist) {
		return prices, nil
	}
	if err != nil {
		return nil, err
	}
	if err := strictjson.Decode(data, &prices); err != nil {
		return nil, err
	}
	if prices == nil {
		return nil, errors.New("invalid usage prices")
	}
	for _, rate := range prices {
		if !ValidPrice(rate) {
			return nil, errors.New("invalid saved model price")
		}
	}
	return prices, nil
}

func SetPrice(ctx context.Context, stateDir string, change api.UsagePriceChange) error {
	path := filepath.Join(stateDir, priceFile)
	lock, err := privatefile.Lock(ctx, path+".lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	prices, err := ReadPrices(stateDir)
	if err != nil {
		return err
	}
	if change.Price == nil {
		delete(prices, change.Model)
	} else {
		prices[change.Model] = *change.Price
	}
	data, err := json.Marshal(prices)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(path, data)
}

// Apply a machine's exact model override to this view. Cached native records keep
// their original reported cost so clearing the override restores its provenance.
func ApplyPrice(r *Record, rate api.UsagePrice) {
	read, write := rate.CacheRead, rate.CacheWrite
	if read == nil {
		read = rate.Input
	}
	if write == nil {
		write = rate.Input
	}
	cost := float64(r.Input)*(*rate.Input/1e6) + float64(r.Output)*(*rate.Output/1e6) +
		float64(r.CacheRead)*(*read/1e6) + float64(r.CacheWrite)*(*write/1e6)
	r.CostUSD, r.Reported, r.PremiumUSD = &cost, false, 0
}

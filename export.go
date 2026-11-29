package goldenpay

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"strconv"
)

// ExportOrdersJSON serializes a slice of orders to indented JSON.
func ExportOrdersJSON(orders []OrderInfo) ([]byte, error) {
	return json.MarshalIndent(orders, "", "  ")
}

// ExportOrdersCSV serializes a slice of orders to UTF-8 CSV with a header row.
func ExportOrdersCSV(orders []OrderInfo) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)

	header := []string{
		"id", "description", "amount", "buyer_username", "buyer_id",
		"chat_id", "status", "subcategory_name",
	}
	if err := w.Write(header); err != nil {
		return nil, err
	}

	for _, o := range orders {
		row := []string{
			o.ID,
			o.Description,
			strconv.FormatInt(int64(o.Amount), 10),
			o.BuyerUsername,
			strconv.FormatInt(o.BuyerID, 10),
			o.ChatID,
			string(o.Status),
			o.SubcategoryName,
		}
		if err := w.Write(row); err != nil {
			return nil, err
		}
	}

	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ExportStatisticsJSON serializes StoreStatistics to indented JSON.
func ExportStatisticsJSON(stats *StoreStatistics) ([]byte, error) {
	return json.MarshalIndent(stats, "", "  ")
}

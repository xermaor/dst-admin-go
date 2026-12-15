package mod

import (
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/pkg/validate"
	"time"
)

// ModUpdateCandidate describes one subscribed workshop mod whose remote
// metadata is newer than the locally recorded metadata.
type ModUpdateCandidate struct {
	ModID           string  `json:"modId"`
	Name            string  `json:"name"`
	LocalUpdatedAt  float64 `json:"localUpdatedAt"`
	RemoteUpdatedAt float64 `json:"remoteUpdatedAt"`
}

// ModUpdateCheck is the result of comparing subscribed mods against Steam
// metadata without downloading any files.
type ModUpdateCheck struct {
	ClusterName string               `json:"clusterName"`
	CheckedAt   time.Time            `json:"checkedAt"`
	Checked     int                  `json:"checked"`
	Updates     []ModUpdateCandidate `json:"updates"`
}

// CheckModUpdates refreshes the persisted "update available" flag and reports
// which subscribed workshop mods have newer remote metadata.
func (s *ModService) CheckModUpdates(clusterName, lang string) (*ModUpdateCheck, error) {
	if s.dstConfig != nil {
		if _, err := s.dstConfig.GetDstConfig(clusterName); err != nil {
			return nil, err
		}
	}
	result := &ModUpdateCheck{
		ClusterName: clusterName,
		CheckedAt:   time.Now(),
		Updates:     []ModUpdateCandidate{},
	}
	if s.db == nil {
		return result, nil
	}
	var modInfos []model.ModInfo
	if err := s.db.Find(&modInfos).Error; err != nil {
		return nil, err
	}
	workshopIDs := make([]string, 0, len(modInfos))
	seen := map[string]bool{}
	for i := range modInfos {
		id := modInfos[i].Modid
		if !validate.WorkshopID(id) || seen[id] {
			continue
		}
		seen[id] = true
		workshopIDs = append(workshopIDs, id)
	}
	result.Checked = len(workshopIDs)
	if len(workshopIDs) == 0 {
		return result, nil
	}

	details, err := s.getPublishedFileDetailsBatched(workshopIDs, 20)
	if err != nil {
		return nil, err
	}
	detailsByID := make(map[string]Publishedfiledetail, len(details))
	for i := range details {
		if details[i].Result != 1 {
			continue
		}
		detailsByID[details[i].Publishedfileid] = details[i]
	}

	updatable := make([]string, 0)
	upToDate := make([]string, 0)
	for _, id := range workshopIDs {
		detail, ok := detailsByID[id]
		if !ok {
			upToDate = append(upToDate, id)
			continue
		}
		var local model.ModInfo
		for i := range modInfos {
			if modInfos[i].Modid == id {
				local = modInfos[i]
				break
			}
		}
		if detail.TimeUpdated > local.LastTime {
			name := detail.Title
			if name == "" {
				name = local.Name
			}
			result.Updates = append(result.Updates, ModUpdateCandidate{
				ModID:           id,
				Name:            name,
				LocalUpdatedAt:  local.LastTime,
				RemoteUpdatedAt: detail.TimeUpdated,
			})
			updatable = append(updatable, id)
			continue
		}
		upToDate = append(upToDate, id)
	}

	if len(updatable) > 0 {
		if err := s.db.Model(&model.ModInfo{}).Where("modid IN ?", updatable).Update("update", true).Error; err != nil {
			return nil, err
		}
	}
	if len(upToDate) > 0 {
		if err := s.db.Model(&model.ModInfo{}).Where("modid IN ?", upToDate).Update("update", false).Error; err != nil {
			return nil, err
		}
	}
	return result, nil
}

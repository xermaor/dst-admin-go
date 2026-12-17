package update

import "log"

// AfterUpdateFunc runs after a successful DST update. Its error is logged but
// does not turn the already-completed game update into a failure.
type AfterUpdateFunc func(clusterName string) error

type hookedUpdate struct {
	next  Update
	after AfterUpdateFunc
}

func (u *hookedUpdate) Update(clusterName string) error {
	if err := u.next.Update(clusterName); err != nil {
		return err
	}
	if u.after != nil {
		if err := u.after(clusterName); err != nil {
			log.Printf("游戏更新后同步工作台资源包失败: cluster=%s error=%v", clusterName, err)
		}
	}
	return nil
}

// WithAfterUpdate wraps updater so hook runs after every successful update.
func WithAfterUpdate(updater Update, hook AfterUpdateFunc) Update {
	if updater == nil {
		return nil
	}
	if hook == nil {
		return updater
	}
	return &hookedUpdate{next: updater, after: hook}
}

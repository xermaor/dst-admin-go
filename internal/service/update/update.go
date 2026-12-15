package update

type Update interface {
	Update(clusterName string) error
}

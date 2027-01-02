//go:build !hubtest

package backup

func (b *Backup) pretendedScratchSpace() (int64, bool) { return 0, false }

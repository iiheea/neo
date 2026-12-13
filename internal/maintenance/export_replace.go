package maintenance

import "rain/internal/store"

func replaceExport(source, target string) error { return store.ReplaceFile(source, target) }

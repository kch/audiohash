module github.com/kch/audiohash

go 1.24

require (
	github.com/kch/7A65 v0.0.0
	github.com/zeebo/xxh3 v1.2.1
)

require golang.org/x/sys v0.30.0 // indirect

replace github.com/kch/7A65 => ../7A65-regions

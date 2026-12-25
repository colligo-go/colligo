package request

import (
	"context"
	"errors"
	"io/fs"
	"slices"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/md5sum"
)

func (in Inputs) readMD5List() ([]md5sum.Entry, error) {
	if in.MD5List == nil {
		return nil, nil
	}
	root := in.MD5List.Dir()
	if in.Root != nil {
		root = *in.Root
	}
	entries, err := md5sum.Read(*in.MD5List, root)
	var malformed *md5sum.Error
	switch {
	case errors.As(err, &malformed):
		return nil, usage("--md5sum: %s, %v", in.MD5List, err)
	case errors.Is(err, fs.ErrNotExist):
		return nil, usage("--md5sum: the list %s does not exist", in.MD5List)
	}
	return entries, err
}

type md5Listed []md5sum.Entry

func (l md5Listed) Resolve(context.Context) (Found, error) {
	files := make([]File, len(l))
	for i, e := range l {
		files[i] = File{Name: e.Name, Origins: []Origin{{Kind: FromListLine, Line: e.Line}}}
	}
	return Found{Files: files}, nil
}

func namesAny(list []md5sum.Entry, files []File) bool {
	listed := map[fsaccess.Key]bool{}
	for _, e := range list {
		listed[fsaccess.KeyOf(e.Name.Raw)] = true
	}
	return slices.ContainsFunc(files, func(f File) bool { return listed[fsaccess.KeyOf(f.Name.Raw)] })
}

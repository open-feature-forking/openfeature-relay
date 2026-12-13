package main

import (
	"flag"
	"os"

	evalv2 "buf.build/gen/go/open-feature/flagd/protocolbuffers/go/flagd/evaluation/v2"
	syncv1 "buf.build/gen/go/open-feature/flagd/protocolbuffers/go/flagd/sync/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

// cmdProtoset writes the descriptor set k6 loads: flag evaluation v2 (flagd-minimal does not serve v1, UC-010), flag
// sync v1, and every file they import, dependencies first (k6 does not walk imports), as test/concurrency does.
func cmdProtoset(args []string) error {
	fs := flag.NewFlagSet("protoset", flag.ExitOnError)
	out := fs.String("out", "", "output file")
	_ = fs.Parse(args)
	set := &descriptorpb.FileDescriptorSet{}
	seen := map[string]bool{}
	var add func(protoreflect.FileDescriptor)
	add = func(fd protoreflect.FileDescriptor) {
		if seen[fd.Path()] {
			return
		}
		seen[fd.Path()] = true
		imports := fd.Imports()
		for i := 0; i < imports.Len(); i++ {
			add(imports.Get(i).FileDescriptor)
		}
		set.File = append(set.File, protodesc.ToFileDescriptorProto(fd))
	}
	add(evalv2.File_flagd_evaluation_v2_evaluation_proto)
	add(syncv1.File_flagd_sync_v1_sync_proto)
	b, err := proto.Marshal(set)
	if err != nil {
		return err
	}
	return os.WriteFile(*out, b, 0o600)
}

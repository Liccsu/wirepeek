package harness

import "testing"

func TestReceiveEncodingProfile(t *testing.T) {
	l := listen(t)
	f := start(t, options(t))
	link := fields{"kind": "tcp-client", "address": l.Addr().String(), "receiveEncoding": "bogus"}
	f.fail("connect", link, "encoding")
	link["receiveEncoding"] = "gbk"
	f.call("save_profile", fields{"name": "legacy", "config": link, "mode": "ascii", "ending": "raw"})
	f.fail("connect", fields{"profile": "legacy", "receiveEncoding": "gb18030"}, "mutually exclusive")
	f.call("connect", fields{"profile": "legacy"})
	conn := accept(t, l)
	for _, b := range []byte("\xd6\xd0\xce\xc4\r\nHardFault\n") {
		if _, err := conn.Write([]byte{b}); err != nil {
			t.Fatal(err)
		}
	}
	hit := f.call("wait_for_log", fields{"text": "中文", "completeOnly": true, "timeoutMs": 1000})
	line := hit["line"].(fields)
	if line["hex"] != "d6d0cec40d0a" || line["text"] != "中文" {
		t.Fatal(hit)
	}
	f.call("wait_for_capture", fields{"onTrigger": true})
	capture := f.call("get_capture", fields{"id": 1})["capture"].(fields)
	if capture["metadata"].(fields)["receive_encoding"] != "gbk" {
		t.Fatal(capture)
	}
	f.call("disconnect", nil)
}

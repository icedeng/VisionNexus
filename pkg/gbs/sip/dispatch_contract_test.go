package sip

import (
	"runtime"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestCommandGroupOrderAndAbort(t *testing.T) {
	server := new(Server)
	var order []string
	group := server.Message(func(c *Context) {
		order = append(order, "enter")
		c.Set("a", 3)
		c.Next()
		order = append(order, "leave")
	})
	group.Use(func(c *Context) {
		if c.GetMustInt("a") != 3 {
			t.Fatal("cache")
		}
		order = append(order, "group")
	})
	group.Handle("Catalog", func(c *Context) { order = append(order, "catalog"); c.Abort() }, func(*Context) { t.Fatal("aborted chain continued") })
	list, ok := server.route.Load("MESSAGE-CATALOG")
	if !ok {
		t.Fatal("missing command")
	}
	c := &Context{index: -1, handlers: list}
	c.Next()
	if !c.IsAborted() || !slices.Equal(order, []string{"enter", "group", "catalog", "leave"}) {
		t.Fatalf("middleware: %v", order)
	}
	if base, ok := server.route.Load("MESSAGE"); !ok || len(base) != 1 {
		t.Fatal("group changed base route")
	}
}

func TestCollectorCompletionAndInactivity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewCollector(func(a, b *int) bool { return *a == *b })
		began := time.Now()
		var flushed []string
		go c.Start(func(key string, values []*int) {
			flushed = append(flushed, key)
			if key == "complete" && (time.Since(began) != 3*time.Second || len(values) != 2 || *values[0] != 1 || *values[1] != 2) {
				t.Errorf("complete: %v", values)
			}
			if key == "partial" && (time.Since(began) != 12*time.Second || len(values) != 1) {
				t.Errorf("partial: %v", values)
			}
			if len(flushed) == 2 {
				runtime.Goexit()
			}
		})
		c.Run("complete")
		c.Run("partial")
		synctest.Wait()
		one, two := 1, 2
		for _, key := range []string{"unknown", "complete", "partial", "complete"} {
			c.Write(&CollectorMsg[int]{Key: key, Data: &one, Total: 2})
		}
		c.Write(&CollectorMsg[int]{Key: "complete", Data: &two, Total: 2})
		time.Sleep(13 * time.Second)
		synctest.Wait()
		if !slices.Equal(flushed, []string{"complete", "partial"}) {
			t.Fatalf("flush order: %v", flushed)
		}
	})
}

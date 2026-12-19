//go:build windows

package capture

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	d3d "github.com/kirides/go-d3d"
	"github.com/kirides/go-d3d/d3d11"
	"github.com/kirides/go-d3d/dxgi"
)

// dxgiCapturer uses the DXGI Desktop Duplication API. The compositor hands us
// the desktop texture on the GPU the moment it changes, along with the dirty
// rectangles, so capture costs ~1 ms instead of a ~20 ms GDI blit, and an idle
// screen costs nothing at all.
type dxgiCapturer struct {
	mu   sync.Mutex
	disp Display

	device *d3d11.ID3D11Device
	ctx    *d3d11.ID3D11DeviceContext
	dup    *dxgi.IDXGIOutputDuplication

	staged   *d3d11.ID3D11Texture2D
	surface  *dxgi.IDXGISurface
	mapped   bool
	acquired bool

	dirty []dxgi.RECT
	moved []dxgi.DXGI_OUTDUPL_MOVE_RECT

	frame Frame
	// Timeout for AcquireNextFrame; Capture blocks at most this long.
	timeoutMs uint32
}

func openDXGI(d Display) (*dxgiCapturer, error) {
	c := &dxgiCapturer{disp: d, timeoutMs: 50}
	if err := c.init(); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *dxgiCapturer) init() error {
	device, ctx, err := d3d11.NewD3D11Device()
	if err != nil {
		return fmt.Errorf("create D3D11 device: %w", err)
	}
	c.device, c.ctx = device, ctx

	var dev1 *dxgi.IDXGIDevice1
	if hr := d3d.HRESULT(device.QueryInterface(dxgi.IID_IDXGIDevice1, &dev1)); hr.Failed() {
		return fmt.Errorf("query IDXGIDevice1: %w", hr)
	}
	defer dev1.Release()

	var pAdapter unsafe.Pointer
	if hr := d3d.HRESULT(dev1.GetParent(dxgi.IID_IDXGIAdapter1, &pAdapter)); hr.Failed() {
		return fmt.Errorf("get adapter: %w", hr)
	}
	adapter := (*dxgi.IDXGIAdapter1)(pAdapter)
	defer adapter.Release()

	// Find the adapter output whose desktop rectangle matches our display.
	for i := uint32(0); ; i++ {
		var out *dxgi.IDXGIOutput
		if hr := d3d.HRESULT(adapter.EnumOutputs(i, &out)); hr.Failed() {
			break
		}
		var out5 *dxgi.IDXGIOutput5
		if hr := d3d.HRESULT(out.QueryInterface(dxgi.IID_IDXGIOutput5, &out5)); hr.Failed() {
			out.Release()
			continue
		}
		desc := dxgi.DXGI_OUTPUT_DESC{}
		out5.GetDesc(&desc)
		r := desc.DesktopCoordinates
		out5.Release()
		if int(r.Left) != c.disp.X || int(r.Top) != c.disp.Y ||
			int(r.Right-r.Left) != c.disp.Width || int(r.Bottom-r.Top) != c.disp.Height {
			out.Release()
			continue
		}
		var out1 *dxgi.IDXGIOutput1
		hr := d3d.HRESULT(out.QueryInterface(dxgi.IID_IDXGIOutput1, &out1))
		out.Release()
		if hr.Failed() {
			return fmt.Errorf("query IDXGIOutput1: %w", hr)
		}
		// DuplicateOutput (not ...1) always yields B8G8R8A8, which our
		// encoder swizzles only for the regions that actually changed.
		hr = d3d.HRESULT(out1.DuplicateOutput(dev1, &c.dup))
		out1.Release()
		if hr.Failed() {
			return fmt.Errorf("DuplicateOutput: %w", hr)
		}
		return nil
	}
	return errors.New("display is not driven by the default GPU adapter")
}

func (c *dxgiCapturer) unmap() {
	if c.mapped {
		c.surface.Unmap()
		c.mapped = false
	}
}

func (c *dxgiCapturer) releaseFrame() {
	if c.acquired {
		c.dup.ReleaseFrame()
		c.acquired = false
	}
}

func (c *dxgiCapturer) Capture() (*Frame, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dup == nil {
		return nil, errors.New("capturer is closed")
	}
	c.unmap()

	var res *dxgi.IDXGIResource
	var info dxgi.DXGI_OUTDUPL_FRAME_INFO
	hr := d3d.HRESULT(c.dup.AcquireNextFrame(c.timeoutMs, &info, &res))
	if hr.Failed() {
		if hr == d3d.DXGI_ERROR_WAIT_TIMEOUT {
			return nil, ErrNoChange
		}
		if hr == d3d.DXGI_ERROR_ACCESS_LOST {
			return nil, ErrAccessLost
		}
		return nil, fmt.Errorf("AcquireNextFrame: %w", hr)
	}
	c.acquired = true
	// Release the frame as soon as the copy is done so the compositor is
	// never blocked on us while we encode. Defers run in reverse order.
	defer c.releaseFrame()
	defer res.Release()

	// Pointer-only updates carry no new desktop image. The first frame
	// always does, because the staging texture does not exist yet.
	if info.AccumulatedFrames == 0 && c.staged != nil {
		return nil, ErrNoChange
	}

	var tex *d3d11.ID3D11Texture2D
	if hr := d3d.HRESULT(res.QueryInterface(d3d11.IID_ID3D11Texture2D, &tex)); hr.Failed() {
		return nil, fmt.Errorf("query desktop texture: %w", hr)
	}
	defer tex.Release()

	if c.staged == nil {
		if err := c.createStage(tex); err != nil {
			return nil, err
		}
		c.ctx.CopyResource2D(c.staged, tex)
	} else if !c.copyDirty(tex, &info) {
		c.ctx.CopyResource2D(c.staged, tex)
	}

	var m dxgi.DXGI_MAPPED_RECT
	if hr := d3d.HRESULT(c.surface.Map(&m, dxgi.DXGI_MAP_READ)); hr.Failed() {
		return nil, fmt.Errorf("map staging surface: %w", hr)
	}
	c.mapped = true
	c.frame.Stride = int(m.Pitch)
	c.frame.Pix = unsafe.Slice((*byte)(m.PBits), int(m.Pitch)*c.frame.Height)
	return &c.frame, nil
}

// copyDirty copies only the changed rectangles from the GPU desktop texture
// into the CPU-readable staging texture. It reports false when a full copy is
// required (moved regions, missing metadata).
func (c *dxgiCapturer) copyDirty(tex *d3d11.ID3D11Texture2D, info *dxgi.DXGI_OUTDUPL_FRAME_INFO) bool {
	if info.TotalMetadataBufferSize == 0 {
		return false
	}
	need := uint32(len(c.moved))
	for {
		if need == 0 {
			need = 8
		}
		if uint32(len(c.moved)) < need {
			c.moved = make([]dxgi.DXGI_OUTDUPL_MOVE_RECT, need)
		}
		hr := d3d.HRESULT(c.dup.GetFrameMoveRects(c.moved, &need))
		if hr == d3d.DXGI_ERROR_MORE_DATA {
			continue
		}
		if hr.Failed() {
			return false
		}
		break
	}
	if need > 0 {
		// Scrolling: the compositor moved pixels. A full copy is simplest
		// and still GPU-side.
		return false
	}
	need = uint32(len(c.dirty))
	for {
		if need == 0 {
			need = 32
		}
		if uint32(len(c.dirty)) < need {
			c.dirty = make([]dxgi.RECT, need)
		}
		hr := d3d.HRESULT(c.dup.GetFrameDirtyRects(c.dirty, &need))
		if hr == d3d.DXGI_ERROR_MORE_DATA {
			continue
		}
		if hr.Failed() {
			return false
		}
		break
	}
	for _, r := range c.dirty[:need] {
		box := d3d11.D3D11_BOX{
			Left: uint32(r.Left), Top: uint32(r.Top), Front: 0,
			Right: uint32(r.Right), Bottom: uint32(r.Bottom), Back: 1,
		}
		c.ctx.CopySubresourceRegion2D(c.staged, 0, box.Left, box.Top, 0, tex, 0, &box)
	}
	return true
}

func (c *dxgiCapturer) createStage(tex *d3d11.ID3D11Texture2D) error {
	desc := d3d11.D3D11_TEXTURE2D_DESC{}
	if hr := d3d.HRESULT(tex.GetDesc(&desc)); hr.Failed() {
		return fmt.Errorf("texture desc: %w", hr)
	}
	desc.Usage = d3d11.D3D11_USAGE_STAGING
	desc.CPUAccessFlags = d3d11.D3D11_CPU_ACCESS_READ
	desc.BindFlags = 0
	desc.MipLevels = 1
	desc.ArraySize = 1
	desc.MiscFlags = 0
	desc.SampleDesc.Count = 1
	if hr := d3d.HRESULT(c.device.CreateTexture2D(&desc, &c.staged)); hr.Failed() {
		return fmt.Errorf("create staging texture: %w", hr)
	}
	if hr := d3d.HRESULT(c.staged.QueryInterface(dxgi.IID_IDXGISurface, &c.surface)); hr.Failed() {
		return fmt.Errorf("query staging surface: %w", hr)
	}
	c.frame = Frame{Width: int(desc.Width), Height: int(desc.Height), BGRA: true}
	return nil
}

func (c *dxgiCapturer) Display() Display { return c.disp }

func (c *dxgiCapturer) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.surface != nil {
		c.unmap()
		c.surface.Release()
		c.surface = nil
	}
	if c.staged != nil {
		c.staged.Release()
		c.staged = nil
	}
	if c.dup != nil {
		c.releaseFrame()
		c.dup.Release()
		c.dup = nil
	}
	if c.ctx != nil {
		c.ctx.Release()
		c.ctx = nil
	}
	if c.device != nil {
		c.device.Release()
		c.device = nil
	}
	c.frame.Pix = nil
	return nil
}

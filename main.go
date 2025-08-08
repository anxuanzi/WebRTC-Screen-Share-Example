package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"log"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/go-vgo/robotgo"
	"github.com/pion/webrtc/v3"
	"github.com/pion/webrtc/v3/pkg/media"
	"github.com/vcaesar/screenshot"
	"golang.org/x/image/draw"
)

// Global variables to manage the WebRTC connection and streaming
var (
	globalPeerConnection *webrtc.PeerConnection
	globalVideoTrack     *webrtc.TrackLocalStaticSample
	connectionMutex      sync.Mutex
)

// SignalingMessage represents WebRTC signaling data
type SignalingMessage struct {
	Type string                     `json:"type"`
	SDP  *webrtc.SessionDescription `json:"sdp,omitempty"`
	ICE  *webrtc.ICECandidate       `json:"ice,omitempty"`
}

// startServer starts the HTTP server with WebRTC signaling endpoints
func startServer() {
	// Serve the main HTML interface
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "index.html")
	})

	// WebRTC signaling endpoints
	http.HandleFunc("/offer", handleOffer)
	http.HandleFunc("/answer", handleAnswer)
	http.HandleFunc("/ice", handleICE)

	fmt.Println("🌐 Web server started on https://localhost:8080")
	fmt.Println("📱 Open your browser and navigate to the URL above")
	fmt.Println("🔗 WebRTC signaling endpoints ready for automatic connection")
	err := http.ListenAndServeTLS(":8080", "/Users/tony/localhost.pem", "/Users/tony/localhost-key.pem", nil)
	if err != nil {
		log.Fatal(err)
	}
}

// handleOffer creates and returns a WebRTC offer
func handleOffer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	if r.Method != "GET" {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	connectionMutex.Lock()
	defer connectionMutex.Unlock()

	// Create new peer connection if needed
	if globalPeerConnection == nil {
		err := createPeerConnection()
		if err != nil {
			http.Error(w, fmt.Sprintf("Failed to create peer connection: %v", err), http.StatusInternalServerError)
			return
		}
	}

	// Create offer
	offer, err := globalPeerConnection.CreateOffer(nil)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to create offer: %v", err), http.StatusInternalServerError)
		return
	}

	// Set local description
	err = globalPeerConnection.SetLocalDescription(offer)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to set local description: %v", err), http.StatusInternalServerError)
		return
	}

	// Wait for ICE gathering
	gatherComplete := webrtc.GatheringCompletePromise(globalPeerConnection)
	<-gatherComplete

	response := SignalingMessage{
		Type: "offer",
		SDP:  globalPeerConnection.LocalDescription(),
	}

	json.NewEncoder(w).Encode(response)
	fmt.Println("📤 Sent WebRTC offer to client")
}

// handleAnswer processes the WebRTC answer from the client
func handleAnswer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	if r.Method != "POST" {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var msg SignalingMessage
	if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
		http.Error(w, fmt.Sprintf("Invalid JSON: %v", err), http.StatusBadRequest)
		return
	}

	connectionMutex.Lock()
	defer connectionMutex.Unlock()

	if globalPeerConnection == nil || msg.SDP == nil {
		http.Error(w, "No active connection or invalid SDP", http.StatusBadRequest)
		return
	}

	// Set remote description
	err := globalPeerConnection.SetRemoteDescription(*msg.SDP)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to set remote description: %v", err), http.StatusInternalServerError)
		return
	}

	response := map[string]string{"status": "success"}
	json.NewEncoder(w).Encode(response)
	fmt.Println("📥 Received and processed WebRTC answer from client")
	fmt.Println("⏳ Waiting for DataChannel 'frames' to open before starting screen capture...")
}

// handleICE processes ICE candidates
func handleICE(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	if r.Method != "POST" {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var msg SignalingMessage
	if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
		http.Error(w, fmt.Sprintf("Invalid JSON: %v", err), http.StatusBadRequest)
		return
	}

	connectionMutex.Lock()
	defer connectionMutex.Unlock()

	if globalPeerConnection == nil || msg.ICE == nil {
		http.Error(w, "No active connection or invalid ICE candidate", http.StatusBadRequest)
		return
	}

	err := globalPeerConnection.AddICECandidate(msg.ICE.ToJSON())
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to add ICE candidate: %v", err), http.StatusInternalServerError)
		return
	}

	response := map[string]string{"status": "success"}
	json.NewEncoder(w).Encode(response)
}

// createPeerConnection initializes a new WebRTC peer connection
func createPeerConnection() error {
	// Configure ICE servers - using Google's STUN server as requested
	config := webrtc.Configuration{
		ICEServers: []webrtc.ICEServer{
			{
				URLs: []string{"stun:stun.l.google.com:19302"},
			},
		},
	}

	var err error
	globalPeerConnection, err = webrtc.NewPeerConnection(config)
	if err != nil {
		return fmt.Errorf("failed to create peer connection: %v", err)
	}

	// Create VP9 video track (placeholder - not actually streamed until a real encoder is used)
	globalVideoTrack, err = webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP9},
		"video",
		"desktop-screen-capture",
	)
	if err != nil {
		return fmt.Errorf("failed to create VP9 video track: %v", err)
	}

	// Add video track to peer connection so browsers create a media receiver
	_, err = globalPeerConnection.AddTrack(globalVideoTrack)
	if err != nil {
		return fmt.Errorf("failed to add video track: %v", err)
	}

	// Create a DataChannel for JPEG frames
	dc, err := globalPeerConnection.CreateDataChannel("frames", nil)
	if err != nil {
		return fmt.Errorf("failed to create data channel: %v", err)
	}

	// Configure backpressure threshold (~8MB) so we can drop if congested
	dc.SetBufferedAmountLowThreshold(4 * 1024 * 1024) // 4MB low watermark

	dc.OnOpen(func() {
		fmt.Println("📡 DataChannel 'frames' opened - starting screen capture stream over DataChannel")
		go streamScreenOverDataChannel(dc)
	})

	dc.OnClose(func() {
		fmt.Println("📴 DataChannel 'frames' closed")
	})

	dc.OnError(func(err error) {
		log.Printf("⚠️ DataChannel error: %v", err)
	})

	// Set up connection state monitoring
	globalPeerConnection.OnICEConnectionStateChange(func(connectionState webrtc.ICEConnectionState) {
		fmt.Printf("🔗 ICE Connection State: %s\n", connectionState.String())
		switch connectionState {
		case webrtc.ICEConnectionStateConnected:
			fmt.Println("✅ WebRTC connection established successfully!")
		case webrtc.ICEConnectionStateFailed:
			fmt.Println("❌ WebRTC connection failed!")
		case webrtc.ICEConnectionStateDisconnected:
			fmt.Println("⚠️  WebRTC connection disconnected")
		}
	})

	return nil
}

func main() {
	// Display startup information
	fmt.Println("🖥️  Desktop Screen Share Server with Automatic WebRTC")
	fmt.Println("=====================================================")

	// Get and display screen dimensions
	screenWidth, screenHeight := robotgo.GetScreenSize()
	fmt.Printf("📺 Screen size: %dx%d\n", screenWidth, screenHeight)
	fmt.Println("🚀 Starting server with automatic WebRTC signaling...")
	fmt.Println("👆 Simply open the webpage and click 'Start Screen Share'!")

	// Start the HTTP server with WebRTC signaling endpoints
	// This will block and run the server indefinitely
	startServer()
}

// streamScreen captures the screen, encodes it with VP9, and sends it to the video track
// This function runs continuously in a goroutine to provide real-time screen sharing
func streamScreen(videoTrack *webrtc.TrackLocalStaticSample) {
	// Get screen dimensions for optimal capture configuration
	width, height := robotgo.GetScreenSize()
	fmt.Printf("🖼️  Screen capture resolution: %dx%d\n", width, height)

	// Configure frame rate for smooth real-time streaming
	// 30 FPS provides excellent smoothness while maintaining reasonable bandwidth usage
	// You can adjust this based on your network capacity and quality requirements
	const targetFPS = 30
	frameDuration := time.Second / targetFPS
	ticker := time.NewTicker(frameDuration)
	defer ticker.Stop()

	fmt.Printf("⏱️  Frame rate configured: %d FPS (%.1fms per frame)\n", targetFPS, float64(frameDuration.Nanoseconds())/1e6)

	frameCount := 0
	startTime := time.Now()

	// Main screen capture loop
	for range ticker.C {
		frameCount++

		// Capture the current screen content
		// screenshot.CaptureRect() captures the entire primary display
		// This is cross-platform and works on Windows, macOS, and Linux
		bounds := screenshot.GetDisplayBounds(0)
		img, err := screenshot.CaptureRect(bounds)
		if err != nil {
			log.Printf("⚠️ Warning: Failed to capture screen: %v - skipping frame", err)
			continue
		}
		if img == nil {
			log.Println("⚠️ Warning: Captured image is nil - skipping frame")
			continue
		}

		// Convert the captured image to VP9-compatible format
		// In a production system, you would use a proper VP9 encoder library
		// such as libvpx or hardware-accelerated encoding
		frameData := imageToVP9Bytes(img)
		if frameData == nil {
			continue // Skip this frame if conversion failed
		}

		// Create a media sample with the encoded frame data
		// The duration must match our target frame rate
		sample := media.Sample{
			Data:     frameData,
			Duration: frameDuration,
		}

		// Send the frame to all connected WebRTC peers
		// This transmits the VP9-encoded frame over the network
		if err := videoTrack.WriteSample(sample); err != nil {
			// Only log errors that aren't due to normal connection closure
			if !strings.Contains(err.Error(), "interceptor is closed") &&
				!strings.Contains(err.Error(), "connection closed") {
				log.Printf("⚠️ Warning: Error sending video frame: %v", err)
			}
		}

		// Display periodic statistics for monitoring
		if frameCount%300 == 0 { // Every 10 seconds at 30 FPS
			elapsed := time.Since(startTime)
			actualFPS := float64(frameCount) / elapsed.Seconds()
			fmt.Printf("📊 Streaming stats: %d frames sent, %.1f FPS average\n", frameCount, actualFPS)
		}
	}
}

// imageToVP9Bytes converts an image to VP9-compatible byte format
// Note: This is a simplified implementation for demonstration purposes
// In production, you should use proper VP9 encoding libraries like:
// - libvpx (Google's reference VP9 implementation)
// - Hardware-accelerated encoders (Intel QSV, NVIDIA NVENC, AMD VCE)
// - FFmpeg with VP9 codec support
func imageToVP9Bytes(img image.Image) []byte {
	if img == nil {
		return nil
	}

	// Get image dimensions
	bounds := img.Bounds()
	width, height := bounds.Max.X, bounds.Max.Y

	// Create a frame buffer in I420 format (YUV 4:2:0 planar)
	// This is the preferred input format for VP9 encoders
	// I420 reduces data size by ~50% compared to RGB while maintaining good quality
	yPlaneSize := width * height
	uvPlaneSize := (width / 2) * (height / 2)
	totalSize := yPlaneSize + (2 * uvPlaneSize)

	buf := make([]byte, totalSize)

	// Convert RGB to I420 (YUV 4:2:0)
	// This conversion provides better compression efficiency for VP9
	yOffset := 0
	uOffset := yPlaneSize
	vOffset := yPlaneSize + uvPlaneSize

	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			r, g, b, _ := img.At(x, y).RGBA()

			// Convert 16-bit values to 8-bit
			r8, g8, b8 := byte(r>>8), byte(g>>8), byte(b>>8)

			// RGB to Y (luminance) conversion using ITU-R BT.601 coefficients
			// Y = 0.299*R + 0.587*G + 0.114*B
			y_val := byte((77*uint16(r8) + 150*uint16(g8) + 29*uint16(b8)) >> 8)
			buf[yOffset+y*width+x] = y_val

			// Subsample U and V components (4:2:0 chroma subsampling)
			// This reduces bandwidth while maintaining perceptual quality
			if x%2 == 0 && y%2 == 0 {
				// U = -0.169*R - 0.331*G + 0.5*B + 128
				u_val := byte(((-43*int16(r8) - 85*int16(g8) + 128*int16(b8)) >> 8) + 128)
				// V = 0.5*R - 0.419*G - 0.081*B + 128
				v_val := byte(((128*int16(r8) - 107*int16(g8) - 21*int16(b8)) >> 8) + 128)

				uvIndex := (y/2)*(width/2) + (x / 2)
				buf[uOffset+uvIndex] = u_val
				buf[vOffset+uvIndex] = v_val
			}
		}
	}

	return buf
}

// Helper functions for base64 encoding/decoding of SDP messages
// These functions handle the WebRTC signaling data exchange

// encode converts a WebRTC SessionDescription to a base64-encoded JSON string
// This makes it easy to copy/paste the SDP data between applications
func encode(obj webrtc.SessionDescription) string {
	b, err := json.Marshal(obj)
	if err != nil {
		panic(fmt.Sprintf("Failed to marshal SDP: %v", err))
	}
	encoded := base64.StdEncoding.EncodeToString(b)
	return encoded
}

// decode converts a base64-encoded JSON string back to a WebRTC SessionDescription
// This reverses the encoding process to reconstruct the SDP data
func decode(in string, obj *webrtc.SessionDescription) error {
	b, err := base64.StdEncoding.DecodeString(in)
	if err != nil {
		return fmt.Errorf("failed to decode base64: %w", err)
	}

	err = json.Unmarshal(b, obj)
	if err != nil {
		return fmt.Errorf("failed to unmarshal SDP: %w", err)
	}

	return nil
}

// streamScreenOverDataChannel captures the screen, scales it down, encodes as JPEG, and sends frames over a DataChannel
func streamScreenOverDataChannel(dc *webrtc.DataChannel) {
	// Tunables
	const targetFPS = 10
	const jpegQuality = 60
	const maxWidth = 1280         // keep frames small enough for DataChannel limits
	const maxPayload = 240 * 1024 // ~240KB safety threshold

	frameDuration := time.Second / targetFPS
	ticker := time.NewTicker(frameDuration)
	defer ticker.Stop()
	defer func(start time.Time) {
		log.Printf("🛑 Stopped screen stream after %.1fs", time.Since(start).Seconds())
	}(time.Now())

	// Initial logging and platform hints
	bounds := screenshot.GetDisplayBounds(0)
	origW, origH := bounds.Dx(), bounds.Dy()
	targetW, targetH := origW, origH
	if origW > maxWidth {
		targetW = maxWidth
		targetH = int(float64(origH) * float64(targetW) / float64(origW))
	}
	log.Printf("🎥 Starting DataChannel screen stream @%d FPS, JPEG Q=%d, source=%dx%d -> target=%dx%d (maxPayload=%dB)", targetFPS, jpegQuality, origW, origH, targetW, targetH, maxPayload)
	if runtime.GOOS == "darwin" {
		log.Printf("ℹ️ macOS hint: Ensure the app has Screen Recording permission (System Settings > Privacy & Security > Screen Recording)")
	}

	framesSent := 0
	startTime := time.Now()
	var (
		lastCaptureMs int64
		lastScaleMs   int64
		lastEncodeMs  int64
		lastSendMs    int64
	)
	firstFrame := true

	for range ticker.C {
		if dc.ReadyState() != webrtc.DataChannelStateOpen {
			log.Println("ℹ️ DataChannel not open, stopping screen stream")
			return
		}

		// Capture current screen
		capStart := time.Now()
		bounds := screenshot.GetDisplayBounds(0)
		img, err := screenshot.CaptureRect(bounds)
		if err != nil {
			log.Printf("⚠️ Capture failed: %v (dropping frame)", err)
			continue
		}
		if img == nil {
			log.Printf("⚠️ Capture returned nil image (dropping frame)")
			continue
		}
		lastCaptureMs = time.Since(capStart).Milliseconds()

		// Optional scale-down to keep JPEG size small
		scaleStart := time.Now()
		srcW, srcH := img.Bounds().Dx(), img.Bounds().Dy()
		outW, outH := srcW, srcH
		if srcW > maxWidth {
			outW = maxWidth
			outH = int(float64(srcH) * float64(outW) / float64(srcW))
		}
		var src image.Image = img
		if outW != srcW || outH != srcH {
			dst := image.NewRGBA(image.Rect(0, 0, outW, outH))
			draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Over, nil)
			src = dst
		}
		lastScaleMs = time.Since(scaleStart).Milliseconds()

		// Encode to JPEG (with adaptive fallback if too big)
		var buf bytes.Buffer
		encStart := time.Now()
		if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: jpegQuality}); err != nil {
			log.Printf("⚠️ JPEG encode failed: %v (dropping frame)", err)
			continue
		}
		lastEncodeMs = time.Since(encStart).Milliseconds()
		frameBytes := buf.Bytes()

		// If frame is too large, adapt by lowering quality and/or further scaling
		if len(frameBytes) > maxPayload {
			adaptStart := time.Now()
			q := jpegQuality - 15
			if q < 30 {
				q = 30
			}
			tempSrc := src
			adaptW, adaptH := outW, outH
			attempts := 0
			for len(frameBytes) > maxPayload && attempts < 3 {
				attempts++
				// Prefer lowering quality first, then scale if still too big
				if q > 35 {
					buf.Reset()
					if err := jpeg.Encode(&buf, tempSrc, &jpeg.Options{Quality: q}); err != nil {
						log.Printf("⚠️ adaptive JPEG encode failed (q=%d): %v", q, err)
						break
					}
					frameBytes = buf.Bytes()
					q -= 10
				} else if adaptW > 640 {
					// scale down by 0.75 and try again
					newW := int(float64(adaptW) * 0.75)
					newH := int(float64(adaptH) * 0.75)
					dst2 := image.NewRGBA(image.Rect(0, 0, newW, newH))
					draw.ApproxBiLinear.Scale(dst2, dst2.Bounds(), tempSrc, tempSrc.Bounds(), draw.Over, nil)
					tempSrc = dst2
					adaptW, adaptH = newW, newH
					buf.Reset()
					if err := jpeg.Encode(&buf, tempSrc, &jpeg.Options{Quality: q}); err != nil {
						log.Printf("⚠️ adaptive JPEG encode failed (scale): %v", err)
						break
					}
					frameBytes = buf.Bytes()
				} else {
					break
				}
			}
			lastScaleMs += time.Since(adaptStart).Milliseconds()
			if len(frameBytes) > maxPayload {
				log.Printf("⚠️ Frame still too large after adaptation: %dB (limit=%dB). Dropping.", len(frameBytes), maxPayload)
				continue
			}
			// Update outW/outH to adapted dims for logging
			outW, outH = adaptW, adaptH
		}

		// Backpressure control: if too much buffered, drop frame
		buffered := dc.BufferedAmount()
		if buffered > uint64(8*1024*1024) { // 8 MB
			log.Printf("⏳ Backpressure: buffered=%dB, drop frame size=%dB (cap=%dms scale=%dms enc=%dms)", buffered, len(frameBytes), lastCaptureMs, lastScaleMs, lastEncodeMs)
			continue
		}

		// Send frame
		sendStart := time.Now()
		if err := dc.Send(frameBytes); err != nil {
			errMsg := err.Error()
			if strings.Contains(strings.ToLower(errMsg), "too big") || strings.Contains(strings.ToLower(errMsg), "message size") {
				log.Printf("⚠️ Frame too big to send (%dB). Consider lowering resolution (maxWidth) or jpegQuality.", len(frameBytes))
			} else if !strings.Contains(errMsg, "interceptor is closed") && !strings.Contains(errMsg, "connection closed") {
				log.Printf("⚠️ Error sending frame: %v", err)
			}
			continue
		}
		lastSendMs = time.Since(sendStart).Milliseconds()

		framesSent++
		if firstFrame {
			firstFrame = false
			log.Printf("✅ First frame sent: size=%dB dims=%dx%d (capture=%dms scale=%dms encode=%dms send=%dms)", len(frameBytes), outW, outH, lastCaptureMs, lastScaleMs, lastEncodeMs, lastSendMs)
		}

		// Periodic stats
		if framesSent%50 == 0 { // roughly every 5 seconds at 10 FPS
			elapsed := time.Since(startTime).Seconds()
			fps := float64(framesSent) / elapsed
			log.Printf("📊 Frame stats: sent=%d avgFPS=%.1f lastSize=%dB (capture=%dms scale=%dms encode=%dms send=%dms) buffered=%dB",
				framesSent, fps, len(frameBytes), lastCaptureMs, lastScaleMs, lastEncodeMs, lastSendMs, dc.BufferedAmount())
		}
	}
}

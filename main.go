package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"log"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/go-vgo/robotgo"
	"github.com/pion/webrtc/v3"
	"github.com/pion/webrtc/v3/pkg/media"
	"github.com/vcaesar/screenshot"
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

	// Create H.264 video track for screen streaming
	globalVideoTrack, err = webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264},
		"video",
		"desktop-screen-capture",
	)
	if err != nil {
		return fmt.Errorf("failed to create H.264 video track: %v", err)
	}

	// Add video track to peer connection so browsers create a media receiver
	_, err = globalPeerConnection.AddTrack(globalVideoTrack)
	if err != nil {
		return fmt.Errorf("failed to add video track: %v", err)
	}

	// DataChannel removed - using H.264 video track for streaming instead

	// Set up connection state monitoring
	globalPeerConnection.OnICEConnectionStateChange(func(connectionState webrtc.ICEConnectionState) {
		fmt.Printf("🔗 ICE Connection State: %s\n", connectionState.String())
		switch connectionState {
		case webrtc.ICEConnectionStateConnected:
			fmt.Println("✅ WebRTC connection established successfully!")
			// Start H.264 video track streaming when connection is established
			fmt.Println("🎥 Starting H.264 video track streaming...")
			go streamScreen(globalVideoTrack)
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

// streamScreen captures the screen, encodes it with H.264, and sends it to the video track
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

		// Convert the captured image to H.264-compatible format
		// In a production system, you would use a proper H.264 encoder library
		// such as x264 or hardware-accelerated encoding
		frameData := imageToH264Bytes(img)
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
		// This transmits the H.264-encoded frame over the network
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

// imageToH264Bytes converts an image to H.264 encoded NAL units using FFmpeg
// This produces actual H.264 frames that Pion WebRTC can transmit properly
func imageToH264Bytes(img image.Image) []byte {
	if img == nil {
		return nil
	}

	// Get image dimensions
	bounds := img.Bounds()
	width, height := bounds.Max.X, bounds.Max.Y

	// Convert image to raw RGB24 format for FFmpeg input
	rgbData := make([]byte, width*height*3)
	i := 0
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			rgbData[i] = byte(r >> 8)
			rgbData[i+1] = byte(g >> 8)
			rgbData[i+2] = byte(b >> 8)
			i += 3
		}
	}

	// Use FFmpeg to encode RGB data to H.264
	// -f rawvideo: input format is raw video
	// -pix_fmt rgb24: pixel format is RGB24
	// -s WxH: frame size
	// -r 30: frame rate (matches our target)
	// -i -: read from stdin
	// -c:v libx264: use x264 encoder
	// -preset ultrafast: fastest encoding
	// -tune zerolatency: optimize for low latency
	// -f h264: output raw H.264 stream
	// -: output to stdout
	cmd := exec.Command("ffmpeg",
		"-f", "rawvideo",
		"-pix_fmt", "rgb24",
		"-s", fmt.Sprintf("%dx%d", width, height),
		"-r", "30",
		"-i", "-",
		"-c:v", "libx264",
		"-preset", "ultrafast",
		"-tune", "zerolatency",
		"-f", "h264",
		"-")

	// Set up pipes
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	stdin, err := cmd.StdinPipe()
	if err != nil {
		log.Printf("Failed to create stdin pipe: %v", err)
		return nil
	}

	// Start FFmpeg
	if err := cmd.Start(); err != nil {
		log.Printf("Failed to start FFmpeg: %v", err)
		return nil
	}

	// Write RGB data to FFmpeg stdin
	if _, err := stdin.Write(rgbData); err != nil {
		log.Printf("Failed to write to FFmpeg: %v", err)
		stdin.Close()
		cmd.Wait()
		return nil
	}
	stdin.Close()

	// Wait for FFmpeg to finish and get output
	if err := cmd.Wait(); err != nil {
		log.Printf("FFmpeg error: %v, stderr: %s", err, stderr.String())
		return nil
	}

	h264Data := stdout.Bytes()
	if len(h264Data) == 0 {
		log.Printf("FFmpeg produced no H.264 data")
		return nil
	}

	return h264Data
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

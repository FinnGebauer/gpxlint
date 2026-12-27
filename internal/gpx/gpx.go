package gpx

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

const gpx11Namespace = "http://www.topografix.com/GPX/1/1"

// Document represents a GPX 1.0/1.1 document.
type Document struct {
	XMLName   xml.Name   `xml:"gpx"`
	Version   string     `xml:"version,attr,omitempty"`
	Creator   string     `xml:"creator,attr,omitempty"`
	Xmlns     string     `xml:"xmlns,attr,omitempty"`
	Metadata  *Metadata  `xml:"metadata,omitempty"`
	Waypoints []Point    `xml:"wpt,omitempty"`
	Routes    []Route    `xml:"rte,omitempty"`
	Tracks    []Track    `xml:"trk,omitempty"`
	Extensions *RawBlock `xml:"extensions,omitempty"`
}

// Metadata holds top-level GPX metadata.
type Metadata struct {
	Name   string `xml:"name,omitempty"`
	Desc   string `xml:"desc,omitempty"`
	Author *Author `xml:"author,omitempty"`
	Time   string `xml:"time,omitempty"`
}

// Author holds optional metadata author info.
type Author struct {
	Name string `xml:"name,omitempty"`
}

// Track represents a GPX <trk>.
type Track struct {
	Name       string    `xml:"name,omitempty"`
	Desc       string    `xml:"desc,omitempty"`
	Type       string    `xml:"type,omitempty"`
	Segments   []Segment `xml:"trkseg"`
	Extensions *RawBlock `xml:"extensions,omitempty"`
}

// Segment represents a GPX <trkseg>.
type Segment struct {
	Points []Point `xml:"trkpt"`
}

// Route represents a GPX <rte>.
type Route struct {
	Name       string    `xml:"name,omitempty"`
	Desc       string    `xml:"desc,omitempty"`
	Points     []Point   `xml:"rtept"`
	Extensions *RawBlock `xml:"extensions,omitempty"`
}

// Point represents a GPX waypoint, trackpoint, or routepoint.
type Point struct {
	Lat        float64   `xml:"lat,attr"`
	Lon        float64   `xml:"lon,attr"`
	Ele        *float64  `xml:"ele,omitempty"`
	Time       string    `xml:"time,omitempty"`
	Name       string    `xml:"name,omitempty"`
	Desc       string    `xml:"desc,omitempty"`
	Sym        string    `xml:"sym,omitempty"`
	Extensions *RawBlock `xml:"extensions,omitempty"`
}

// RawBlock preserves arbitrary inner XML (such as Garmin/Strava <extensions>).
type RawBlock struct {
	InnerXML string `xml:",innerxml"`
}

// ParsedTime attempts to parse the point's timestamp string.
func (p Point) ParsedTime() (time.Time, bool) {
	s := strings.TrimSpace(p.Time)
	if s == "" {
		return time.Time{}, false
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05Z",
		"2006-01-02T15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// Clone returns a deep copy of the Point.
func (p Point) Clone() Point {
	cp := p
	if p.Ele != nil {
		v := *p.Ele
		cp.Ele = &v
	}
	if p.Extensions != nil {
		ext := *p.Extensions
		cp.Extensions = &ext
	}
	return cp
}

// Clone returns a deep copy of the Document.
func (d *Document) Clone() *Document {
	if d == nil {
		return nil
	}
	cp := *d
	if d.Metadata != nil {
		m := *d.Metadata
		if d.Metadata.Author != nil {
			a := *d.Metadata.Author
			m.Author = &a
		}
		cp.Metadata = &m
	}
	if d.Extensions != nil {
		ext := *d.Extensions
		cp.Extensions = &ext
	}
	if d.Waypoints != nil {
		cp.Waypoints = make([]Point, len(d.Waypoints))
		for i, w := range d.Waypoints {
			cp.Waypoints[i] = w.Clone()
		}
	}
	if d.Routes != nil {
		cp.Routes = make([]Route, len(d.Routes))
		for i, r := range d.Routes {
			rc := r
			if r.Extensions != nil {
				ext := *r.Extensions
				rc.Extensions = &ext
			}
			rc.Points = make([]Point, len(r.Points))
			for j, pt := range r.Points {
				rc.Points[j] = pt.Clone()
			}
			cp.Routes[i] = rc
		}
	}
	if d.Tracks != nil {
		cp.Tracks = make([]Track, len(d.Tracks))
		for i, trk := range d.Tracks {
			tc := trk
			if trk.Extensions != nil {
				ext := *trk.Extensions
				tc.Extensions = &ext
			}
			tc.Segments = make([]Segment, len(trk.Segments))
			for j, seg := range trk.Segments {
				pts := make([]Point, len(seg.Points))
				for k, pt := range seg.Points {
					pts[k] = pt.Clone()
				}
				tc.Segments[j] = Segment{Points: pts}
			}
			cp.Tracks[i] = tc
		}
	}
	return &cp
}

// TotalPoints returns the total number of trackpoints and routepoints in the document.
func (d *Document) TotalPoints() int {
	total := 0
	for _, trk := range d.Tracks {
		for _, seg := range trk.Segments {
			total += len(seg.Points)
		}
	}
	for _, rte := range d.Routes {
		total += len(rte.Points)
	}
	return total
}

// Read parses a GPX document from an io.Reader.
func Read(r io.Reader) (*Document, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read gpx: %w", err)
	}
	return Parse(data)
}

// ReadFile parses a GPX document from a file path.
func ReadFile(path string) (*Document, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Read(f)
}

// Parse decodes raw GPX XML bytes into a Document.
func Parse(data []byte) (*Document, error) {
	var doc Document
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse gpx xml: %w", err)
	}
	if doc.XMLName.Local != "gpx" {
		return nil, fmt.Errorf("unexpected root element <%s>, expected <gpx>", doc.XMLName.Local)
	}
	return &doc, nil
}

// Marshal serializes a Document into clean, indented GPX 1.1 XML.
func (d *Document) Marshal() ([]byte, error) {
	out := d.Clone()
	out.XMLName = xml.Name{Local: "gpx"}
	if out.Version == "" {
		out.Version = "1.1"
	}
	if out.Creator == "" {
		out.Creator = "gpxlint"
	}
	if out.Xmlns == "" {
		out.Xmlns = gpx11Namespace
	}

	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(out); err != nil {
		return nil, fmt.Errorf("marshal gpx xml: %w", err)
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

// Write writes the GPX document to an io.Writer.
func (d *Document) Write(w io.Writer) error {
	data, err := d.Marshal()
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// WriteFile writes the GPX document to a file path.
func (d *Document) WriteFile(path string) error {
	data, err := d.Marshal()
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
